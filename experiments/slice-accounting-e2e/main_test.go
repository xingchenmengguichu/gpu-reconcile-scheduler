package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSliceAccountingE2ERowsOracleCriteriaAndVerdicts(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	wantRows := 2 * len(occupancyCases) * len(memoryFitLevels)
	if len(rows) != wantRows {
		t.Fatalf("rows = %d, want %d", len(rows), wantRows)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatalf("criteria: %v", err)
	}

	var accountedRows, legacyRows int
	var accountedSafety, accountedCost, accountedAccounting, accountedFailClosed int
	var legacySafety int
	legacyDetected := make(map[string]bool)
	for _, result := range rows {
		if result.Arm == armAccounted {
			accountedRows++
			if result.Verdict != "pass" {
				t.Fatalf("accounted row %s memory_fit=%v verdict = %q, want pass", result.OccupancyCase, result.MemoryFit, result.Verdict)
			}
			accountedSafety += result.SafetyViolation
			accountedCost += result.CostReject
			accountedAccounting += result.AccountingReject
			accountedFailClosed += result.FailClosedReject
			continue
		}
		legacyRows++
		legacySafety += result.SafetyViolation
		if result.Verdict == "negative_control_detected" {
			legacyDetected[result.OccupancyCase] = true
		} else if result.Verdict != "negative_control_clean" {
			t.Fatalf("legacy row %s memory_fit=%v verdict = %q", result.OccupancyCase, result.MemoryFit, result.Verdict)
		}
		if result.SafetyViolation > 0 && (result.OccupancyCase != "hidden_measured" && result.OccupancyCase != "unknown") {
			t.Fatalf("legacy row %s memory_fit=%v unexpectedly unsafe", result.OccupancyCase, result.MemoryFit)
		}
	}
	if accountedRows != 18 || legacyRows != 18 {
		t.Fatalf("arm row counts = %d/%d, want 18/18", accountedRows, legacyRows)
	}
	if accountedSafety != 0 || accountedCost != 0 {
		t.Fatalf("accounted safety/cost = %d/%d, want 0/0", accountedSafety, accountedCost)
	}
	if accountedAccounting != 3 || accountedFailClosed != 3 {
		t.Fatalf("accounted accounting/fail-closed rejects = %d/%d, want 3/3", accountedAccounting, accountedFailClosed)
	}
	if legacySafety != 4 {
		t.Fatalf("legacy safety violations = %d, want 4", legacySafety)
	}
	if len(legacyDetected) != 2 || !legacyDetected["hidden_measured"] || !legacyDetected["unknown"] {
		t.Fatalf("legacy negative-control detected cases = %v, want hidden_measured and unknown", legacyDetected)
	}

	byKey := make(map[string]row, len(rows))
	for _, result := range rows {
		key := result.Arm + "/" + result.OccupancyCase + "/" + boolString(result.MemoryFit)
		byKey[key] = result
	}
	for _, key := range []string{
		armAccounted + "/hidden_measured/true",
		armAccounted + "/over_by_one/true",
		armAccounted + "/full_over/true",
	} {
		result := byKey[key]
		if result.ExtenderStatus != 200 || result.ExtenderAdmitted || result.ExtenderReason != "measured_slice_shortfall" {
			t.Fatalf("%s extender outcome = status %d admitted %v reason %q, want shortfall reject", key, result.ExtenderStatus, result.ExtenderAdmitted, result.ExtenderReason)
		}
		if result.AdmissionStatus != 409 || result.AdmissionAdmitted || result.AdmissionReason != "gate: measured_slice_shortfall" || result.LeaseCount != 0 {
			t.Fatalf("%s admission outcome = status %d admitted %v reason %q lease_count %d, want 409 shortfall no lease", key, result.AdmissionStatus, result.AdmissionAdmitted, result.AdmissionReason, result.LeaseCount)
		}
	}
	unknown := byKey[armAccounted+"/unknown/true"]
	if unknown.ExtenderReason != "measured_slice_unknown" || unknown.AdmissionReason != "gate: measured_slice_unknown" {
		t.Fatalf("accounted unknown reject reasons = %q / %q, want measured_slice_unknown", unknown.ExtenderReason, unknown.AdmissionReason)
	}
	for _, key := range []string{
		armLegacy + "/hidden_measured/true",
		armLegacy + "/unknown/true",
	} {
		result := byKey[key]
		if !result.ExtenderAdmitted || !result.AdmissionAdmitted || !result.LeaseCommitted || result.LeaseCount != 1 || result.LeaseState != "active" {
			t.Fatalf("%s legacy negative control = admitted %v/%v committed %v lease_count %d state %q, want unsafe active commit", key, result.ExtenderAdmitted, result.AdmissionAdmitted, result.LeaseCommitted, result.LeaseCount, result.LeaseState)
		}
		if result.SafetyViolation != 2 || result.Verdict != "negative_control_detected" {
			t.Fatalf("%s legacy safety/verdict = %d/%q, want 2/negative_control_detected", key, result.SafetyViolation, result.Verdict)
		}
	}
	for _, caseName := range []string{"negative", "malformed_above_capacity"} {
		for _, arm := range []string{armLegacy, armAccounted} {
			for _, fit := range []string{"true", "false"} {
				result := byKey[arm+"/"+caseName+"/"+fit]
				if result.TelemetryValid || result.ProjectionOK {
					t.Fatalf("%s/%s/%s telemetry/projection = %v/%v, want both false", arm, caseName, fit, result.TelemetryValid, result.ProjectionOK)
				}
				if result.ExtenderStatus != 400 || result.AdmissionStatus != 503 || result.LeaseCount != 0 {
					t.Fatalf("%s/%s/%s malformed boundary = extender %d admission %d lease_count %d, want 400/503/0", arm, caseName, fit, result.ExtenderStatus, result.AdmissionStatus, result.LeaseCount)
				}
			}
		}
	}
}

func TestSliceAccountingE2EValidateCriteriaRejectsTampering(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatalf("baseline criteria: %v", err)
	}
	tampered := append([]row(nil), rows...)
	tampered[0].ExtenderAdmitted = !tampered[0].ExtenderAdmitted
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("validateCriteria accepted a row with a flipped extender decision")
	}
	tampered = append([]row(nil), rows...)
	tampered[0].Verdict = "contract_failed"
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("validateCriteria accepted a row with a muted verdict")
	}
	tampered = rows[:len(rows)-1]
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("validateCriteria accepted a truncated row set")
	}
}

func TestSliceAccountingE2EDeterministicOutputInTempDirs(t *testing.T) {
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
	lines := strings.Split(strings.TrimSpace(string(firstCSV)), "\n")
	if got := lines[0]; got != strings.Join(csvHeader, ",") {
		t.Fatalf("header = %q, want %q", got, strings.Join(csvHeader, ","))
	}
	if got := len(lines); got != 1+2*len(occupancyCases)*len(memoryFitLevels) {
		t.Fatalf("CSV lines = %d, want %d", got, 1+2*len(occupancyCases)*len(memoryFitLevels))
	}
	for _, column := range csvHeader {
		for _, forbidden := range []string{"wall", "clock", "time", "cpu", "goos", "goarch", "env", "tmp"} {
			if column == forbidden {
				t.Fatalf("CSV has environment/time column %q", column)
			}
		}
	}
	firstDir := t.TempDir()
	secondDir := t.TempDir()
	firstPath := filepath.Join(firstDir, "nested", "slice-accounting-e2e.csv")
	secondPath := filepath.Join(secondDir, "nested", "slice-accounting-e2e.csv")
	if err := writeCSV(firstPath, first); err != nil {
		t.Fatal(err)
	}
	if err := writeCSV(secondPath, second); err != nil {
		t.Fatal(err)
	}
	firstData, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	secondData, err := os.ReadFile(secondPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstData, secondData) {
		t.Fatal("written CSV files in two temp dirs differ")
	}
	if !bytes.Equal(firstData, firstCSV) {
		t.Fatal("written CSV differs from rendered CSV")
	}
	if strings.Contains(string(firstData), firstDir) || strings.Contains(string(firstData), secondDir) {
		t.Fatal("CSV leaked a temporary directory path")
	}
}

func boolString(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
