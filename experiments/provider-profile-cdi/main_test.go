package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderProfileCDIWalkAndCriteria(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatalf("criteria: %v", err)
	}
	if len(rows) != len(expectedPositiveCases)+len(expectedNegativeCases) {
		t.Fatalf("rows = %d, want %d", len(rows), len(expectedPositiveCases)+len(expectedNegativeCases))
	}
	byCase := make(map[string]row, len(rows))
	for _, r := range rows {
		byCase[r.CaseID] = r
	}
	for _, name := range expectedPositiveCases {
		r := byCase[name]
		if r.CaseKind != positiveCaseKind || r.Rejected || !r.SelectorMatch || r.Verdict != "pass" {
			t.Fatalf("positive case %s = %+v", name, r)
		}
		if r.CDIDeviceName != name || r.CDIKind != expectedCDIKind || r.CDIQualifiedName != expectedCDIKind+"="+name {
			t.Fatalf("positive case %s CDI identity = %+v", name, r)
		}
		if r.AttributeDomain != expectedDomain || r.ProviderAttributes == "" || r.SliceAttributes == "" || r.ClaimSelector == "" {
			t.Fatalf("positive case %s attributes/selector missing: %+v", name, r)
		}
		if !strings.Contains(r.SliceAttributes, expectedDomain+"/card_uuid="+r.CardUUID) ||
			!strings.Contains(r.ClaimSelector, expectedDomain+"/device_id="+r.DeviceName) {
			t.Fatalf("positive case %s selector walk missing identity: %+v", name, r)
		}
	}
	if byCase["gpu-0"].Profile != "whole" || byCase["gpu-0"].MemoryMiB != 40960 || byCase["gpu-0"].SliceCount != 1 {
		t.Fatalf("whole GPU row = %+v", byCase["gpu-0"])
	}
	if byCase["gpu-0-mig-0-0"].Profile != "1g.5gb" || byCase["gpu-0-mig-0-0"].MemoryMiB != 5120 ||
		byCase["gpu-0-mig-0-0"].ComputeSlices != 1 || byCase["gpu-0-mig-0-0"].PartitionID != "mig-0-0" {
		t.Fatalf("MIG partition row = %+v", byCase["gpu-0-mig-0-0"])
	}

	negativeKinds := map[string]string{
		"duplicate_uuid":         "duplicate_uuid",
		"unknown_profile":        "unknown_profile",
		"over_capacity_geometry": "over_capacity_geometry",
		"generation_change":      "generation_mismatch",
		"wrong_selector":         "selector_mismatch",
	}
	for caseID, wantKind := range negativeKinds {
		r := byCase[caseID]
		if r.CaseKind != negativeCaseKind || !r.Rejected || r.SelectorMatch || r.ErrorKind != wantKind || r.Verdict != "pass" {
			t.Fatalf("negative case %s = %+v, want rejected error %q", caseID, r, wantKind)
		}
	}
	if byCase["generation_change"].ClaimGeneration != 1 || byCase["generation_change"].SliceGeneration != 2 {
		t.Fatalf("generation change generations = %+v", byCase["generation_change"])
	}
	if !strings.Contains(byCase["wrong_selector"].ClaimSelector, expectedDomain+"/partition_id=mig-0-9") {
		t.Fatalf("wrong selector claim selector = %q", byCase["wrong_selector"].ClaimSelector)
	}
}

func TestProviderProfileCDISelectorSemantics(t *testing.T) {
	attributes := map[string]string{"gpu.example/a": "1", "gpu.example/b": "2"}
	if !matchExactSelector(attributes, map[string]string{"gpu.example/a": "1"}) {
		t.Fatal("exact selector subset did not match")
	}
	if matchExactSelector(attributes, map[string]string{}) {
		t.Fatal("empty selector matched")
	}
	if matchExactSelector(attributes, map[string]string{"gpu.example/a": "2"}) {
		t.Fatal("wrong selector value matched")
	}
	if matchExactSelector(attributes, map[string]string{"gpu.example/missing": "1"}) {
		t.Fatal("missing selector attribute matched")
	}
	if matchExactSelector(attributes, map[string]string{"gpu.example/a": "1", "gpu.example/missing": "2"}) {
		t.Fatal("partially missing selector matched")
	}
	if !matchesClaim(attributes, map[string]string{"gpu.example/a": "1"}, 1, 1) {
		t.Fatal("matching generation did not match")
	}
	if matchesClaim(attributes, map[string]string{"gpu.example/a": "1"}, 1, 2) {
		t.Fatal("generation mismatch matched")
	}
	if matchesClaim(attributes, map[string]string{"gpu.example/a": "1"}, 0, 0) {
		t.Fatal("zero generation matched")
	}
}

func TestProviderProfileCDIDeterminismAndCSV(t *testing.T) {
	first, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	second, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	firstCSV, err := renderCSV(first)
	if err != nil {
		t.Fatal(err)
	}
	secondCSV, err := renderCSV(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, secondCSV) {
		t.Fatal("two runs produced different CSV bytes")
	}
	records, err := csv.NewReader(bytes.NewReader(firstCSV)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(first)+1 {
		t.Fatalf("CSV records = %d, want %d", len(records), len(first)+1)
	}
	if got := strings.Join(records[0], ","); got != strings.Join(csvHeader, ",") {
		t.Fatalf("header = %q, want %q", got, strings.Join(csvHeader, ","))
	}
	for _, column := range csvHeader {
		for _, forbidden := range []string{"wall", "clock", "time", "cpu", "goos", "goarch", "env"} {
			if column == forbidden {
				t.Fatalf("CSV has environment/time column %q", column)
			}
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "provider-profile-cdi.csv")
	if err := writeCSV(path, first); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, firstCSV) {
		t.Fatal("written CSV differs from rendered CSV")
	}
}

func TestProviderProfileCDIValidateCriteriaRejectsTampering(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	rows[0].SelectorMatch = false
	if err := validateCriteria(rows); err == nil {
		t.Fatal("validateCriteria accepted a positive row with selector_match=false")
	}

	rows, err = runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	rows[len(expectedPositiveCases)].Rejected = false
	if err := validateCriteria(rows); err == nil {
		t.Fatal("validateCriteria accepted a negative row that was not rejected")
	}

	rows, err = runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	rows[1].CDIQualifiedName = "wrong"
	if err := validateCriteria(rows); err == nil {
		t.Fatal("validateCriteria accepted a tampered CDI identity")
	}
}
