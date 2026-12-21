package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrictHardEndInvariants(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 12 {
		t.Fatalf("rows = %d, want 12", len(rows))
	}
	legacyPremature, strictRejected, terminalBooked := 0, 0, 0
	for _, r := range rows {
		switch {
		case r.Arm == armLegacy && r.LeaseState == stateActive:
			if !r.Booked || r.StartMillis != 2000 || r.PrematureReuse != 1 || r.OracleViolation != 0 {
				t.Fatalf("legacy active row = %+v", r)
			}
			legacyPremature++
		case r.Arm == armStrict && r.LeaseState == stateActive:
			if r.Booked || r.Rejected != 1 || r.PrematureReuse != 0 || r.OracleViolation != 0 {
				t.Fatalf("strict active row = %+v", r)
			}
			strictRejected++
		default:
			if !r.Booked || r.StartMillis != r.NowMillis || r.WaitMillis != 0 || r.PrematureReuse != 0 || r.OracleViolation != 0 {
				t.Fatalf("terminal row = %+v", r)
			}
			terminalBooked++
		}
	}
	if legacyPremature != 3 || strictRejected != 3 || terminalBooked != 6 {
		t.Fatalf("counts legacyPremature=%d strictRejected=%d terminalBooked=%d", legacyPremature, strictRejected, terminalBooked)
	}
}

func TestStrictHardEndDeterminism(t *testing.T) {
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
	path := filepath.Join(dir, "strict-hard-end.csv")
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
