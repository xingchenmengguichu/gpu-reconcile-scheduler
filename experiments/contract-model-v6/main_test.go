package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"
)

const (
	expectedModelCount       = 3
	expectedArmRowCount      = 14
	expectedContractArmCount = 3
	expectedNegativeArmCount = 11
	expectedCSVColumnCount   = 10
)

var expectedCSVHeader = []string{
	"model", "arm", "reachable_states", "transitions", "max_depth",
	"activation_commit_clock_violation",
	"activation_slice_accounting_violation",
	"reservation_reset_identity_violation",
	"total_violations",
	"verdict",
}

func TestContractModelV6CriteriaAndMutantsDetected(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatalf("criteria failed: %v", err)
	}
	if len(armSpecs) != expectedArmRowCount || len(rows) != expectedArmRowCount {
		t.Fatalf("got %d specs and %d rows, want %d", len(armSpecs), len(rows), expectedArmRowCount)
	}
	if len(counterNames) != expectedModelCount || len(modelCounters) != expectedModelCount {
		t.Fatalf("counters=%d models=%d, want %d", len(counterNames), len(modelCounters), expectedModelCount)
	}
	modelsSeen := make(map[string]bool, expectedModelCount)
	contracts, negativeArms := 0, 0
	negativeByModel := make(map[string]int, expectedModelCount)
	for index, row := range rows {
		spec := armSpecs[index]
		primaryCounter, ok := modelCounters[row.Model]
		if !ok {
			t.Fatalf("row %d model %q has no primary counter", index+1, row.Model)
		}
		modelsSeen[row.Model] = true
		primary := row.Counters[primaryCounter]
		if !spec.ExpectsViolation {
			contracts++
			if row.Arm != armContract {
				t.Fatalf("%s/%s contract spec has wrong arm name", row.Model, row.Arm)
			}
			if primary != 0 || row.TotalViolations != 0 || row.Verdict != verdictPass {
				t.Fatalf("%s/%s contract violations: primary=%d total=%d verdict=%s",
					row.Model, row.Arm, primary, row.TotalViolations, row.Verdict)
			}
			continue
		}
		negativeArms++
		negativeByModel[row.Model]++
		if row.Arm == armContract {
			t.Fatalf("%s/%s negative arm must not use contract arm name", row.Model, row.Arm)
		}
		if primary <= 0 || row.TotalViolations != primary || row.Verdict != verdictViolationDetected {
			t.Fatalf("%s/%s expected primary %s > 0, got primary=%d total=%d verdict=%s",
				row.Model, row.Arm, primaryCounter, primary, row.TotalViolations, row.Verdict)
		}
	}
	if contracts != expectedContractArmCount || negativeArms != expectedNegativeArmCount {
		t.Fatalf("contracts=%d negative arms=%d, want %d/%d",
			contracts, negativeArms, expectedContractArmCount, expectedNegativeArmCount)
	}
	if len(modelsSeen) != expectedModelCount {
		t.Fatalf("models seen=%d, want %d", len(modelsSeen), expectedModelCount)
	}
	for model := range modelCounters {
		if negativeByModel[model] == 0 {
			t.Fatalf("model %q has no negative control arm", model)
		}
	}
	for _, want := range []string{
		armEntryClockFreshness, armEntryClockWindow, armSkipFreshness, armSkipWindow,
		armAcceptUnknownSlice, armAcceptNegativeSlice, armIgnoreSliceShortfall, armLegacyIgnoreSliceFields,
		armDeletePodByName, armDeleteAllocatedClaim, armDropRequestOnReset,
	} {
		found := false
		for _, spec := range armSpecs {
			if spec.Arm == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("required arm %q missing", want)
		}
	}
}

func TestContractModelV6DeterminismAndCSV(t *testing.T) {
	first, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	second, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	firstBytes, err := renderCSV(first)
	if err != nil {
		t.Fatal(err)
	}
	secondBytes, err := renderCSV(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatal("two runs produced different CSV bytes")
	}
	header := csvHeader()
	if len(header) != expectedCSVColumnCount || len(expectedCSVHeader) != expectedCSVColumnCount {
		t.Fatalf("header columns=%d expected=%d, want %d", len(header), len(expectedCSVHeader), expectedCSVColumnCount)
	}
	for index, want := range expectedCSVHeader {
		if header[index] != want {
			t.Fatalf("header column %d = %q, want %q", index, header[index], want)
		}
	}
	records, err := csv.NewReader(bytes.NewReader(firstBytes)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != expectedArmRowCount+1 {
		t.Fatalf("CSV records=%d, want header + %d rows", len(records), expectedArmRowCount)
	}
	for index, record := range records {
		if len(record) != expectedCSVColumnCount {
			t.Fatalf("record %d columns=%d, want %d", index, len(record), expectedCSVColumnCount)
		}
	}
	if records[1][0] != modelActivationCommitClock || records[1][1] != armContract || records[1][len(records[1])-1] != verdictPass {
		t.Fatalf("first data row = %v, want activation_commit_clock/contract/pass", records[1])
	}
	dir := t.TempDir()
	firstPath := filepath.Join(dir, "contract-model-v6.csv")
	if err := writeCSV(firstPath, first); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, firstBytes) {
		t.Fatal("writeCSV bytes differ from renderCSV")
	}
}

func TestContractModelV6SearchLimitFailsClosed(t *testing.T) {
	limits := searchLimits{MaxStates: 1, MaxTransitions: 100, MaxDepth: 10}
	if _, err := exploreWithLimits(activationCommitClockInitialState(), func(state activationCommitClockState) []activationCommitClockState {
		return activationCommitClockNextStates(armContract, state)
	}, activationCommitClockViolates, limits); err == nil {
		t.Fatal("state cap did not fail closed")
	}
	limits = searchLimits{MaxStates: 100, MaxTransitions: 100, MaxDepth: 0}
	if _, err := exploreWithLimits(activationCommitClockInitialState(), func(state activationCommitClockState) []activationCommitClockState {
		return activationCommitClockNextStates(armContract, state)
	}, activationCommitClockViolates, limits); err == nil {
		t.Fatal("invalid depth limit did not fail closed")
	}
}

func TestContractModelV6TamperedArmsFailCriteria(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]Result(nil), rows...)
	tampered[0].Counters = cloneCounters(tampered[0].Counters)
	tampered[0].Counters[counterActivationCommitClock] = 1
	tampered[0].TotalViolations = 1
	tampered[0].Verdict = verdictContractFailed
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("contract violation passed criteria")
	}
	tampered = append([]Result(nil), rows...)
	tampered[1].Counters = cloneCounters(tampered[1].Counters)
	tampered[1].Counters[counterActivationCommitClock] = 0
	tampered[1].TotalViolations = 0
	tampered[1].Verdict = verdictMutantMissed
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("missed negative control passed criteria")
	}
}

func cloneCounters(source map[string]int) map[string]int {
	copied := make(map[string]int, len(source))
	for key, value := range source {
		copied[key] = value
	}
	return copied
}
