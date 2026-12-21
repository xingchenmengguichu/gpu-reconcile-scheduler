package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLeaseIdentityInvariants(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 42 {
		t.Fatalf("rows = %d, want 42", len(rows))
	}
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.Scenario+"/"+r.Arm+"/"+r.ErrorKind]++
		if r.OracleViolation != 0 || r.Verdict != "pass" {
			t.Fatalf("failed row %+v", r)
		}
	}
	if counts["terminal_release_without_evidence/legacy/none"] != 3 ||
		counts["terminal_release_without_evidence/strict/terminal_evidence_required"] != 3 ||
		counts["activation_after_window/legacy/none"] != 3 ||
		counts["activation_after_window/strict/after_window"] != 3 {
		t.Fatalf("unexpected strict/legacy counts = %+v", counts)
	}
}

func TestLeaseIdentityDeterminism(t *testing.T) {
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
	path := filepath.Join(dir, "lease-identity.csv")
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
