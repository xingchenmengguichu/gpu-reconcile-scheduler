package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControllerProgressInvariants(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 36 {
		t.Fatalf("rows = %d, want 36", len(rows))
	}
	contractPassed, mutantStuck := 0, 0
	for _, r := range rows {
		if r.OracleViolation != 0 || r.Verdict != "pass" {
			t.Fatalf("failed row %+v", r)
		}
		if r.Arm == armContract {
			if r.Stuck != 0 || r.Deadlock != 0 {
				t.Fatalf("contract stuck row %+v", r)
			}
			contractPassed++
		} else if r.Deadlock == 1 {
			mutantStuck++
		}
	}
	if contractPassed != 12 || mutantStuck != 12 {
		t.Fatalf("contractPassed=%d mutantStuck=%d, want 12/12", contractPassed, mutantStuck)
	}
}

func TestControllerProgressDeterminism(t *testing.T) {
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
	if got := strings.Split(strings.TrimSpace(string(firstCSV)), "\n")[0]; got != strings.Join(csvHeader, ",") {
		t.Fatalf("header = %q, want %q", got, strings.Join(csvHeader, ","))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "controller-progress.csv")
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
