package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"
)

const expectedRefinementV4Rows = 9

func TestContractRefinementV4MatrixAndNegativeControls(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != expectedRefinementV4Rows {
		t.Fatalf("rows=%d, want %d", len(rows), expectedRefinementV4Rows)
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
		t.Fatal("refinement-v4 matrix is not byte-deterministic")
	}
	records, err := csv.NewReader(bytes.NewReader(first)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != expectedRefinementV4Rows+1 || len(records[0]) != len(csvHeader) {
		t.Fatalf("CSV shape records=%d columns=%d", len(records), len(records[0]))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "contract-refinement-v4.csv")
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

func TestRefinementV4ObservationsAreStable(t *testing.T) {
	if got := commitFreshnessObservation(true); got != "stale_rejected_409;pending;cards_at_3000" {
		t.Fatalf("strict commit freshness = %q", got)
	}
	if got := commitFreshnessObservation(false); got != "legacy_active;activation=3000" {
		t.Fatalf("legacy commit freshness = %q", got)
	}
	if got := activationWindowObservation(false); got != "rejected_after_window;pending;unchanged" {
		t.Fatalf("scheduled commit window = %q", got)
	}
	if got := activationWindowObservation(true); got != "rejected_after_window;pending;unchanged" {
		t.Fatalf("hard commit window = %q", got)
	}
	if got := activationWindowEntryClockControl(); got != "entry_clock_active;activation=1500" {
		t.Fatalf("legacy entry window = %q", got)
	}
	if got := strictSliceObservation(true); got != "unknown_rejected;negative_rejected;valid_admitted" {
		t.Fatalf("strict slice accounting = %q", got)
	}
	if got := strictSliceObservation(false); got != "legacy_unknown_admitted;legacy_negative_admitted;valid_admitted" {
		t.Fatalf("legacy slice accounting = %q", got)
	}
	if got := activationReplayObservation(); got != "replayed_active;activation=1500;clock_calls=0;check_calls=0" {
		t.Fatalf("activation replay = %q", got)
	}
	if got := activationReplayLegacyControl(); got != "retry_rejected;no_replay" {
		t.Fatalf("legacy replay = %q", got)
	}
}

func TestRefinementV4CoversRequiredCasesAndComponents(t *testing.T) {
	required := map[string]bool{
		"activation_commit_freshness":        false,
		"activation_commit_scheduled_window": false,
		"activation_commit_hard_window":      false,
		"strict_slice_unknown_negative":      false,
		"activation_replay_idempotency":      false,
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
	for _, component := range []string{"pkg/admission", "pkg/lease", "pkg/reconcile"} {
		if !components[component] {
			t.Errorf("component %q is not covered", component)
		}
	}
	if contracts != 5 || controls != 4 {
		t.Fatalf("matrix shape contracts=%d controls=%d, want 5/4", contracts, controls)
	}
}
