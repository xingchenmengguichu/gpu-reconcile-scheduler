package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"
)

const expectedRefinementV2Rows = 10

func TestContractRefinementV2MatrixAndNegativeControls(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != expectedRefinementV2Rows {
		t.Fatalf("rows=%d, want %d", len(rows), expectedRefinementV2Rows)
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
		t.Fatal("refinement-v2 matrix is not byte-deterministic")
	}
	records, err := csv.NewReader(bytes.NewReader(first)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != expectedRefinementV2Rows+1 || len(records[0]) != len(csvHeader) {
		t.Fatalf("CSV shape records=%d columns=%d", len(records), len(records[0]))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "contract-refinement-v2.csv")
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
}

func TestRefinementV2ObservationsAreStable(t *testing.T) {
	if got := strictHardEndObservation(true); got != "no_booking" {
		t.Fatalf("strict hard end = %q", got)
	}
	if got := strictHardEndObservation(false); got != "booked" {
		t.Fatalf("legacy hard end = %q", got)
	}
	if got := holdIntervalObservation(true); got != "hold_disjoint" {
		t.Fatalf("hold-safe = %q", got)
	}
	if got := holdIntervalObservation(false); got != "hold_overlap" {
		t.Fatalf("legacy hold = %q", got)
	}
	if got := evictionEvidenceObservation(); got != "podgone_blocked;released_allowed" {
		t.Fatalf("eviction evidence = %q", got)
	}
	if got := draStaleReleaseObservation(); got != "blocked_then_allocated" {
		t.Fatalf("dra stale release = %q", got)
	}
	if got := sliceAccountingObservation(true); got != "unknown_rejected;valid_admitted" {
		t.Fatalf("strict slice accounting = %q", got)
	}
	if got := sliceAccountingObservation(false); got != "unknown_admitted;valid_admitted" {
		t.Fatalf("legacy slice accounting = %q", got)
	}
	if got := strictEvidenceObservation(true); got != "rejected_then_released" {
		t.Fatalf("strict evidence = %q", got)
	}
	if got := strictEvidenceObservation(false); got != "released_without_evidence" {
		t.Fatalf("legacy evidence = %q", got)
	}
}
