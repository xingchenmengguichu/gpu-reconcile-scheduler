package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSliceAccountingInvariantsAndCriteria(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2*len(occupancyCases)*len(memoryFitLevels) {
		t.Fatalf("rows = %d, want %d", len(rows), 2*len(occupancyCases)*len(memoryFitLevels))
	}
	if err := validateCriteria(rows); err != nil {
		t.Fatalf("criteria: %v", err)
	}

	legacyViolations := 0
	accountedFailClosed := 0
	accountedAccountingRejects := 0
	for _, row := range rows {
		occupancy := occupancyCase{
			Name:               row.OccupancyCase,
			MeasuredSliceKnown: row.MeasuredSliceKnown,
			DeclaredUsedSlices: row.DeclaredUsedSlices,
			MeasuredUsedSlices: row.MeasuredUsedSlices,
			SliceCount:         row.SliceCount,
			PodSlices:          row.PodSlices,
		}
		want := expectedAdmit(row.Arm, occupancy, row.MemoryFit)
		if row.Admitted != want {
			t.Fatalf("%s/%s memory_fit=%v admitted=%v want=%v reason=%q",
				row.Arm, row.OccupancyCase, row.MemoryFit, row.Admitted, want, row.Reason)
		}
		if row.Arm == armLegacy {
			legacyViolations += row.SafetyViolation
			continue
		}
		if row.SafetyViolation != 0 || row.CostReject != 0 {
			t.Fatalf("accounted arm violated criteria: %+v", row)
		}
		accountedFailClosed += row.FailClosedReject
		accountedAccountingRejects += row.AccountingReject
	}
	if legacyViolations == 0 {
		t.Fatal("legacy negative control admitted no unsafe slice occupancy")
	}
	if accountedFailClosed != 3 {
		t.Fatalf("accounted fail-closed rejects = %d, want 3 (unknown/negative/malformed memory-fit cells)", accountedFailClosed)
	}
	if accountedAccountingRejects != 3 {
		t.Fatalf("accounted occupancy rejects = %d, want 3 (over_by_one/full_over/hidden_measured memory-fit cells)", accountedAccountingRejects)
	}
}

func TestSliceAccountingDeterministicOutput(t *testing.T) {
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
	for _, column := range csvHeader {
		for _, forbidden := range []string{"wall", "clock", "time", "cpu", "goos", "goarch", "env"} {
			if column == forbidden {
				t.Fatalf("CSV has environment/time column %q", column)
			}
		}
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "slice-accounting.csv")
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
