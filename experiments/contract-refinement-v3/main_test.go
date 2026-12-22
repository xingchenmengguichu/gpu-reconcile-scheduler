package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"
)

const expectedRefinementV3Rows = 7

func TestContractRefinementV3MatrixAndNegativeControls(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != expectedRefinementV3Rows {
		t.Fatalf("rows=%d, want %d", len(rows), expectedRefinementV3Rows)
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
		t.Fatal("refinement-v3 matrix is not byte-deterministic")
	}
	records, err := csv.NewReader(bytes.NewReader(first)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != expectedRefinementV3Rows+1 || len(records[0]) != len(csvHeader) {
		t.Fatalf("CSV shape records=%d columns=%d", len(records), len(records[0]))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "contract-refinement-v3.csv")
	if err := os.WriteFile(path, first, 0o644); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, first) {
		t.Fatal("written CSV differs from rendered CSV")
	}

	tampered := append([]row(nil), rows...)
	tampered[0].Observed = "wrong"
	tampered[0].RefinementMatch = 0
	tampered[0].OracleViolation = 1
	tampered[0].Verdict = "contract_failed"
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("tampered contract row passed criteria")
	}

	tampered = append([]row(nil), rows...)
	tampered[1].Observed = tampered[1].Expected
	tampered[1].RefinementMatch = 1
	tampered[1].OracleViolation = 0
	tampered[1].Verdict = "pass"
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("missed negative control passed criteria")
	}

	tampered = append([]row(nil), rows...)
	tampered[0].CaseID = "different_case"
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("row identity mismatch passed criteria")
	}
}

func TestRefinementV3ObservationsAreStable(t *testing.T) {
	if got := recoveryCapacityObservation(true); got != "held_after_reopen;released_after_evidence;no_resurrect" {
		t.Fatalf("strict recovery capacity = %q", got)
	}
	if got := recoveryCapacityObservation(false); got != "released_without_evidence;still_terminal_after_reopen" {
		t.Fatalf("legacy recovery capacity = %q", got)
	}
	if got := evidenceBoundsObservation(true); got != "zero_rejected;prestart_rejected;preactivation_rejected;future_rejected;valid_released" {
		t.Fatalf("strict evidence bounds = %q", got)
	}
	if got := evidenceBoundsObservation(false); got != "released_without_evidence" {
		t.Fatalf("legacy evidence bounds = %q", got)
	}
	if got := evictionSnapshotObservation(); got != "restored_no_early_return;replay_noop;released_once;missing_rejected;corrupt_rejected;invalid_restore_rejected" {
		t.Fatalf("eviction snapshot = %q", got)
	}
	if got := restoreConflictObservation(); got != "claim_rejected;claimuid_rejected;allocation_rejected;partition_rejected;terminal_history_allowed" {
		t.Fatalf("restore conflicts = %q", got)
	}
	if got := placementCapacityObservation(); got != "active_blocked;terminal_booked" {
		t.Fatalf("placement capacity projection = %q", got)
	}
}

func TestRefinementV3CoversRequiredCasesAndComponents(t *testing.T) {
	required := map[string]bool{
		"recovery_capacity_terminal_durable": false,
		"evidence_bounds_zero_or_future":     false,
		"eviction_snapshot_restart":          false,
	}
	components := map[string]bool{}
	contracts, controls := 0, 0
	for _, spec := range caseSpecs {
		if _, ok := required[spec.ID]; ok {
			required[spec.ID] = true
		}
		components[spec.Component] = true
		if spec.ExpectsMismatch {
			controls++
		} else {
			contracts++
		}
	}
	for id, seen := range required {
		if !seen {
			t.Errorf("required case %q is missing", id)
		}
	}
	for _, component := range []string{"pkg/lease", "pkg/preempt", "pkg/placement"} {
		if !components[component] {
			t.Errorf("component %q is not covered", component)
		}
	}
	if contracts < 4 || controls < 2 {
		t.Fatalf("matrix shape contracts=%d controls=%d, want >=4 contracts and >=2 negative controls", contracts, controls)
	}
}
