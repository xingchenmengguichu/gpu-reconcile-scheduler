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
	frozenCSVSHA256       = "65b21c8f2e07be8cae7c748072c8cc7c616b1d0a0b23acd47a9d5aaf19dde77a"
	frozenSummarySHA256   = "d784f89f38785d9d8995e3a81d7ea891d4d91ffe9511ad496bda785b72a775ed"
	expectedRowCount      = 84
	expectedScenarioCount = 7
)

func TestActiveFaultsDeterminismAndPins(t *testing.T) {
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
	checkedInCSV, err := os.ReadFile(filepath.Join("active-faults.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-faults.csv")
	}
	if len(firstRows) != expectedRowCount {
		t.Fatalf("row count = %d, want %d", len(firstRows), expectedRowCount)
	}
	if len(scenarioRunners()) != expectedScenarioCount {
		t.Fatalf("scenario count = %d, want %d", len(scenarioRunners()), expectedScenarioCount)
	}
	if failedCheckCount(firstRows) != 0 {
		t.Fatalf("failed check count = %d, want 0", failedCheckCount(firstRows))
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
		"runner=experiments/active-faults\n",
		"evidence_class=deterministic_fault\n",
		"claim_grade=false\n",
		"seed=20261230\n",
		"scenarios=7\n",
		"rows=84\n",
		"checks=84\n",
		"failures=0\n",
		"criteria=pass\n",
	} {
		if !strings.Contains(string(summaryData), want) {
			t.Fatalf("summary missing %q", want)
		}
	}

	for _, runner := range scenarioRunners() {
		if count := countScenarioRows(firstRows, runner.Name); count == 0 {
			t.Fatalf("scenario %s has no metric rows", runner.Name)
		}
	}
	assertFaultMetric(t, firstRows, scenarioReadOnlyJournalDirectory, "readonly_directory", "writable_check_rejected", 1)
	assertFaultMetric(t, firstRows, scenarioReadOnlyJournalDirectory, "readonly_directory", "readyz_rejected", 503)
	assertFaultMetric(t, firstRows, scenarioReadOnlyJournalDirectory, "readonly_directory", "reserve_rejected", 500)
	assertFaultMetric(t, firstRows, scenarioReadOnlyJournalDirectory, "readonly_directory", "journal_unchanged", 1)
	assertFaultMetric(t, firstRows, scenarioReadOnlyJournalDirectory, "readonly_directory", "capacity_returned_once", 1)
	assertFaultMetric(t, firstRows, scenarioTruncatedCorruptJournalTail, "truncated_tail", "open_rejected", 1)
	assertFaultMetric(t, firstRows, scenarioTruncatedCorruptJournalTail, "corrupt_tail", "open_rejected", 1)
	assertFaultMetric(t, firstRows, scenarioTruncatedCorruptJournalTail, "original_active", "original_active_preserved", 1)
	assertFaultMetric(t, firstRows, scenarioWriterLockBusy, "writer_lock_busy", "reserve_busy_rejected", 503)
	assertFaultMetric(t, firstRows, scenarioWriterLockBusy, "writer_lock_busy", "backup_busy_rejected", 1)
	assertFaultMetric(t, firstRows, scenarioWriterLockBusy, "writer_lock_busy", "no_duplicate_lease_after_retry", 1)
	assertFaultMetric(t, firstRows, scenarioClockRollback, "clock_rollback", "complete_rollback_rejected", 409)
	assertFaultMetric(t, firstRows, scenarioClockRollback, "clock_rollback", "heartbeat_rollback_rejected", 409)
	assertFaultMetric(t, firstRows, scenarioClockRollback, "clock_rollback", "capacity_returned_once", 1)
	assertFaultMetric(t, firstRows, scenarioBackupRestore, "backup", "backup_verified", 1)
	assertFaultMetric(t, firstRows, scenarioBackupRestore, "backup", "tampered_restore_rejected", 1)
	assertFaultMetric(t, firstRows, scenarioBackupRestore, "backup", "backup_active_lease_restored", 1)
	assertFaultMetric(t, firstRows, scenarioCompaction, "compaction", "compaction_removed", 3)
	assertFaultMetric(t, firstRows, scenarioCompaction, "compaction", "leases_after_compaction", 1)
	assertFaultMetric(t, firstRows, scenarioCompaction, "compaction", "compacted_request_rejected", 409)
	assertFaultMetric(t, firstRows, scenarioCompaction, "compaction", "lease_id_sequence_preserved", 1)
	assertFaultMetric(t, firstRows, scenarioRestartRecovery, "restart_recovery", "active_lease_recovered", 1)
	assertFaultMetric(t, firstRows, scenarioRestartRecovery, "restart_recovery", "missing_evidence_rejected", 409)
	assertFaultMetric(t, firstRows, scenarioRestartRecovery, "restart_recovery", "terminal_state_persisted_after_restart", 1)
	assertFaultMetric(t, firstRows, scenarioRestartRecovery, "restart_recovery", "duplicate_capacity_rejected", 409)

	records, err := csv.NewReader(bytes.NewReader(firstCSV)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(firstRows)+1 {
		t.Fatalf("CSV records = %d, want header plus %d rows", len(records), len(firstRows))
	}
	if len(records[0]) != len(resultHeader) {
		t.Fatalf("CSV header columns = %d, want %d", len(records[0]), len(resultHeader))
	}
	for index, name := range resultHeader {
		if records[0][index] != name {
			t.Fatalf("header column %d = %q, want %q", index, records[0][index], name)
		}
	}
	for rowIndex, record := range records[1:] {
		if len(record) != len(resultHeader) {
			t.Fatalf("CSV row %d columns = %d, want %d", rowIndex+1, len(record), len(resultHeader))
		}
		if record[2] != evidenceClassDeterministicFault {
			t.Fatalf("CSV row %d evidence_class = %q, want %q", rowIndex+1, record[2], evidenceClassDeterministicFault)
		}
		if record[6] != "true" {
			t.Fatalf("CSV row %d pass = %q, want true", rowIndex+1, record[6])
		}
	}
}

func assertFaultMetric(t *testing.T, rows []metricRow, scenario, caseName, metric string, expected int64) {
	t.Helper()
	found := false
	for _, row := range rows {
		if row.Scenario == scenario && row.Case == caseName && row.Metric == metric {
			found = true
			if row.Observed != expected || row.Expected != expected || !row.Pass {
				t.Fatalf("%s/%s %s = observed %d expected %d pass %t, want %d", scenario, caseName, metric, row.Observed, row.Expected, row.Pass, expected)
			}
		}
	}
	if !found {
		t.Fatalf("%s/%s %s is missing", scenario, caseName, metric)
	}
}

func TestWriteArtifacts(t *testing.T) {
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
	csvPath := filepath.Join(directory, "nested", "active-faults.csv")
	summaryPath := filepath.Join(directory, "nested", "summary.txt")
	if err := writeOutput(csvPath, csvData); err != nil {
		t.Fatal(err)
	}
	if err := writeOutput(summaryPath, summaryData); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{csvPath: csvData, summaryPath: summaryData} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s bytes differ", path)
		}
	}
}

func TestSummaryMarksFailedCheck(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	csvData, err := renderCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	rows[0].Observed++
	rows[0].Pass = rows[0].Observed == rows[0].Expected
	summary := string(renderSummary(rows, csvData, true))
	if !strings.Contains(summary, "failures=1\n") || !strings.Contains(summary, "criteria=fail\n") {
		t.Fatalf("summary did not report failure:\n%s", summary)
	}
	healthyRows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	summary = string(renderSummary(healthyRows, csvData, false))
	if !strings.Contains(summary, "repeat_matches=false\n") || !strings.Contains(summary, "criteria=fail\n") {
		t.Fatalf("summary did not report repeat mismatch:\n%s", summary)
	}
}
