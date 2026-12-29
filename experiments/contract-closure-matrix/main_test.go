package main

import (
	"bytes"
	"encoding/csv"
	"testing"
)

const expectedClosureRows = 66

func TestContractClosureMatrixDeterministicAndPassing(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != expectedClosureRows {
		t.Fatalf("rows=%d, want %d", len(rows), expectedClosureRows)
	}
	first, err := renderCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	again, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	second, err := renderCSV(again)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("closure matrix is not byte-deterministic")
	}
	records, err := csv.NewReader(bytes.NewReader(first)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != expectedClosureRows+1 || len(records[0]) != len(csvHeader) {
		t.Fatalf("CSV shape records=%d columns=%d", len(records), len(records[0]))
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Scenario+"/"+row.Stage] = true
	}
	for _, required := range []string{
		"strict_clean_reopen/restart_reopen",
		"stale_activation_replan/stale_activation_rejected",
		"strict_hard_end_restart/strict_hard_end_window",
		"dra_stale_generation/dra_stale_blocked",
		"dra_stale_generation/eviction_evidence_order",
	} {
		if !seen[required] {
			t.Fatalf("required closure stage %q missing", required)
		}
	}
	tampered := append([]row(nil), rows...)
	tampered[0].Observed = "wrong"
	tampered[0].Pass = 0
	tampered[0].Verdict = "failed"
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("tampered closure row passed criteria")
	}
}
