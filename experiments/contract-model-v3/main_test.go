package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContractModelV3Criteria(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	contracts, mutants := 0, 0
	for _, r := range rows {
		if r.Arm == armContract {
			contracts++
			if r.Violations != 0 {
				t.Fatalf("contract violations: %+v", r)
			}
		} else {
			mutants++
			if r.Violations == 0 {
				t.Fatalf("mutant missed: %+v", r)
			}
		}
	}
	if contracts != 4 || mutants != 4 {
		t.Fatalf("contracts=%d mutants=%d, want 4/4", contracts, mutants)
	}
}

func TestContractModelV3Determinism(t *testing.T) {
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
	if got := strings.Split(strings.TrimSpace(string(firstCSV)), "\n")[0]; got != strings.Join(header, ",") {
		t.Fatalf("header = %q, want %q", got, strings.Join(header, ","))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "contract-model-v3.csv")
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
