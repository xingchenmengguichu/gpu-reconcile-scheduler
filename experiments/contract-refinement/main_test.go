package main

import (
	"bytes"
	"testing"
)

func TestContractRefinementMatrix(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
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
		t.Fatal("refinement matrix is not byte-deterministic")
	}
	tampered := append([]row(nil), rows...)
	tampered[0].Observed = "wrong"
	tampered[0].RefinementMatch = 0
	tampered[0].OracleViolation = 1
	tampered[0].Verdict = "contract_failed"
	if err := validateCriteria(tampered); err == nil {
		t.Fatal("tampered refinement row passed criteria")
	}
}
