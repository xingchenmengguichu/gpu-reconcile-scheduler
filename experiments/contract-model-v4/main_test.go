package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	expectedModelCount       = 16
	expectedArmRowCount      = 62
	expectedContractArmCount = 16
	expectedNegativeArmCount = 46
	expectedCSVColumnCount   = 23
)

var expectedCSVHeader = []string{
	"model", "arm", "reachable_states", "transitions", "max_depth",
	"capacity_resurrection_violation",
	"preterminal_window_release_violation",
	"activation_window_violation",
	"durable_policy_violation",
	"evidence_bounds_violation",
	"slice_accounting_violation",
	"dual_channel_violation",
	"restore_conflict_violation",
	"activation_revalidation_violation",
	"replacepool_stale_violation",
	"replay_evidence_violation",
	"pending_reclaim_violation",
	"strict_config_violation",
	"eviction_snapshot_violation",
	"etcd_fencing_violation",
	"fair_progress_violation",
	"total_violations",
	"verdict",
}

func TestContractModelV4CriteriaAndMutantsDetected(t *testing.T) {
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
}

func TestContractModelV4DeterminismAndCSV(t *testing.T) {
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
	for index, want := range expectedCSVHeader {
		if records[0][index] != want {
			t.Fatalf("CSV header column %d = %q, want %q", index, records[0][index], want)
		}
	}
	if records[1][0] != modelRecoveryCapacity || records[1][1] != armContract || records[1][len(records[1])-1] != verdictPass {
		t.Fatalf("first data row = %v, want recovery_capacity/contract/pass", records[1])
	}

	dir := t.TempDir()
	firstPath := filepath.Join(dir, "contract-model-v4.csv")
	if err := writeCSV(firstPath, first); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, firstBytes) {
		t.Fatal("written CSV differs from rendered CSV")
	}
	secondPath := filepath.Join(dir, "contract-model-v4-repeat.csv")
	if err := writeCSV(secondPath, second); err != nil {
		t.Fatal(err)
	}
	repeated, err := os.ReadFile(secondPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, repeated) {
		t.Fatal("separate writes produced different CSV bytes")
	}
}

func TestExploreWithLimitsFailsClosed(t *testing.T) {
	expand := func(state int) []int { return []int{state + 1} }
	noViolation := func(int) bool { return false }
	cases := []struct {
		name   string
		limits searchLimits
		want   string
	}{
		{name: "state cap", limits: searchLimits{MaxStates: 2, MaxTransitions: 100, MaxDepth: 10}, want: "state cap"},
		{name: "transition cap", limits: searchLimits{MaxStates: 100, MaxTransitions: 2, MaxDepth: 10}, want: "transition cap"},
		{name: "depth cap", limits: searchLimits{MaxStates: 100, MaxTransitions: 100, MaxDepth: 1}, want: "depth cap"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stats, err := exploreWithLimits(0, expand, noViolation, tc.limits)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want containing %q", err, tc.want)
			}
			if stats != (searchStats{}) {
				t.Fatalf("failed search returned partial stats: %+v", stats)
			}
		})
	}
}

func TestValidateCriteriaRejectsFailures(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatalf("baseline criteria failed: %v", err)
	}
	cloneRows := func() []Result {
		cloned := make([]Result, len(rows))
		for index, row := range rows {
			cloned[index] = row
			cloned[index].Counters = make(map[string]int, len(row.Counters))
			for name, value := range row.Counters {
				cloned[index].Counters[name] = value
			}
		}
		return cloned
	}

	contractBroken := cloneRows()
	contractModel := contractBroken[0].Model
	contractPrimary := modelCounters[contractModel]
	contractBroken[0].Counters[contractPrimary] = 1
	contractBroken[0].TotalViolations = 1
	contractBroken[0].Verdict = verdictViolationDetected
	if err := validateCriteria(contractBroken); err == nil {
		t.Fatal("contract violation was accepted")
	}

	mutantMissed := cloneRows()
	for index := range mutantMissed {
		if armSpecs[index].ExpectsViolation {
			mutantMissed[index].Counters[modelCounters[mutantMissed[index].Model]] = 0
			mutantMissed[index].TotalViolations = 0
			mutantMissed[index].Verdict = verdictMutantMissed
			break
		}
	}
	if err := validateCriteria(mutantMissed); err == nil {
		t.Fatal("missed negative control was accepted")
	}

	truncated := cloneRows()
	if err := validateCriteria(truncated[:len(truncated)-1]); err == nil {
		t.Fatal("truncated row set was accepted")
	}
}
