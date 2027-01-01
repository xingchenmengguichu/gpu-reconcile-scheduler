package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	frozenCSVSHA256     = "3b483ea7f75d623f90e2ee6a6d08f2b10ca0464ad376093c1dc646588a13471b"
	frozenSummarySHA256 = "5f881b02c9d0288d7895fd5d1d9bf802bbb79f880f68235db20389ec0fa0e64e"
	expectedRowCount    = 79
)

func TestActiveOptimizationDeterminismAndPins(t *testing.T) {
	firstRows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	firstCSV, err := renderCSV(firstRows)
	if err != nil {
		t.Fatal(err)
	}
	secondRows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	secondCSV, err := renderCSV(secondRows)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, secondCSV) {
		t.Fatal("two in-process runs produced different CSV bytes")
	}
	digest := sha256.Sum256(firstCSV)
	if got := hex.EncodeToString(digest[:]); got != frozenCSVSHA256 {
		t.Fatalf("CSV SHA-256 = %s, want %s; regenerate data before editing this test", got, frozenCSVSHA256)
	}
	checkedInCSV, err := os.ReadFile(filepath.Join("active-optimization.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-optimization.csv")
	}
	if len(firstRows) != expectedRowCount {
		t.Fatalf("row count = %d, want %d", len(firstRows), expectedRowCount)
	}
	if failed := failedCheckCount(firstRows); failed != 0 {
		t.Fatalf("failed check count = %d, want 0", failed)
	}
	summaryData := renderSummary(firstRows, firstCSV, true)
	summaryDigest := sha256.Sum256(summaryData)
	if got := hex.EncodeToString(summaryDigest[:]); got != frozenSummarySHA256 {
		t.Fatalf("summary SHA-256 = %s, want %s", got, frozenSummarySHA256)
	}
	checkedInSummary, err := os.ReadFile(filepath.Join("summary.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(summaryData, checkedInSummary) {
		t.Fatal("rendered summary differs from checked-in summary.txt")
	}
	for _, want := range []string{
		"runner=experiments/active-optimization\n",
		"evidence_class=deterministic_model\n",
		"claim_grade=false\n",
		"seed=20270101\n",
		"scenarios=3\n",
		"rows=79\n",
		"checks=79\n",
		"failures=0\n",
		"criteria=pass\n",
	} {
		if !strings.Contains(string(summaryData), want) {
			t.Fatalf("summary missing %q", want)
		}
	}
	assertOptimizationMetric(t, firstRows, scenarioCatalogIndex, armNaive, 8, "work_units", 28)
	assertOptimizationMetric(t, firstRows, scenarioCatalogIndex, armIndexed, 8, "work_units", 16)
	assertOptimizationMetric(t, firstRows, scenarioCatalogIndex, armNaive, 512, "work_units", 130816)
	assertOptimizationMetric(t, firstRows, scenarioCatalogIndex, armIndexed, 512, "work_units", 1024)
	assertOptimizationMetric(t, firstRows, scenarioCatalogIndex, armIndexed, 128, "duplicate_pairs", 2)
	assertOptimizationMetric(t, firstRows, scenarioCatalogIndex, armIndexed, 128, "production_conflicts", 4)
	assertOptimizationMetric(t, firstRows, scenarioCatalogIndex, armNaive, 32, "outputs_equal", 1)
	assertOptimizationMetric(t, firstRows, scenarioOperations, armNaive, 120, "work_units", 2040)
	assertOptimizationMetric(t, firstRows, scenarioOperations, armIndexed, 120, "work_units", 1140)
	assertOptimizationMetric(t, firstRows, scenarioOperations, armIndexed, 120, "index_build_steps", 600)
	assertOptimizationMetric(t, firstRows, scenarioOperations, armIndexed, 120, "candidate_steps", 540)
	assertOptimizationMetric(t, firstRows, scenarioOperations, armIndexed, 120, "production_matches", 1)
	assertOptimizationMetric(t, firstRows, scenarioOperations, armIndexed, 240, "index_work_less_than_naive", 1)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armNaive, 26, "lookup_steps", 351)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armIndexed, 26, "build_steps", 26)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armIndexed, 26, "lookup_steps", 26)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armIndexed, 26, "total_steps", 52)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armIndexed, 26, "replays", 26)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armIndexed, 26, "conflict_detected", 1)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armIndexed, 26, "ledger_verifies", 1)
	assertOptimizationMetric(t, firstRows, scenarioLedgerReplay, armIndexed, 26, "free_region_cards", 4)

	records, err := csv.NewReader(bytes.NewReader(firstCSV)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(firstRows)+1 {
		t.Fatalf("CSV records = %d, want header plus %d rows", len(records), len(firstRows))
	}
	for rowIndex, record := range records[1:] {
		if len(record) != len(resultHeader) {
			t.Fatalf("CSV row %d columns = %d, want %d", rowIndex+1, len(record), len(resultHeader))
		}
		if record[3] != evidenceClassOptimization || record[7] != "true" {
			t.Fatalf("CSV row %d = %v", rowIndex+1, record)
		}
	}
}

func assertOptimizationMetric(t *testing.T, rows []metricRow, scenario, arm string, size int, metric string, expected int64) {
	t.Helper()
	for _, row := range rows {
		if row.Scenario == scenario && row.Arm == arm && row.Size == size && row.Metric == metric {
			if row.Observed != expected || row.Expected != expected || !row.Pass {
				t.Fatalf("%s/%s/%d %s = observed %d expected %d pass %t, want %d",
					scenario, arm, size, metric, row.Observed, row.Expected, row.Pass, expected)
			}
			return
		}
	}
	t.Fatalf("%s/%s/%d %s is missing", scenario, arm, size, metric)
}

func TestWriteOptimizationArtifacts(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	csvData, err := renderCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	summaryData := renderSummary(rows, csvData, true)
	directory := t.TempDir()
	csvPath := filepath.Join(directory, "nested", "active-optimization.csv")
	summaryPath := filepath.Join(directory, "nested", "summary.txt")
	if err := writeOutput(csvPath, csvData); err != nil {
		t.Fatal(err)
	}
	if err := writeOutput(summaryPath, summaryData); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(csvPath); err != nil || !bytes.Equal(got, csvData) {
		t.Fatalf("written CSV mismatch: %v", err)
	}
	if got, err := os.ReadFile(summaryPath); err != nil || !bytes.Equal(got, summaryData) {
		t.Fatalf("written summary mismatch: %v", err)
	}
}
