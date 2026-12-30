package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

var resultHeader = []string{
	"scenario",
	"case",
	"evidence_class",
	"metric",
	"observed",
	"expected",
	"pass",
}

func renderCSV(rows []metricRow) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(resultHeader); err != nil {
		return nil, fmt.Errorf("write CSV header: %w", err)
	}
	for _, row := range rows {
		record := []string{
			row.Scenario,
			row.Case,
			row.EvidenceClass,
			row.Metric,
			strconv.FormatInt(row.Observed, 10),
			strconv.FormatInt(row.Expected, 10),
			strconv.FormatBool(row.Pass),
		}
		if err := writer.Write(record); err != nil {
			return nil, fmt.Errorf("write CSV row: %w", err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("flush CSV: %w", err)
	}
	return buffer.Bytes(), nil
}

func renderSummary(rows []metricRow, csvData []byte, repeatMatches bool) []byte {
	failures := failedCheckCount(rows)
	digest := sha256.Sum256(csvData)
	criteria := "pass"
	if failures != 0 || !repeatMatches {
		criteria = "fail"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-faults\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClassDeterministicFault)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "scenarios=%d\n", len(scenarioRunners()))
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	for _, runner := range scenarioRunners() {
		checks := 0
		scenarioFailures := 0
		for _, row := range rows {
			if row.Scenario != runner.Name {
				continue
			}
			checks++
			if !row.Pass {
				scenarioFailures++
			}
		}
		fmt.Fprintf(&builder, "scenario_%s_checks=%d\n", runner.Name, checks)
		fmt.Fprintf(&builder, "scenario_%s_failures=%d\n", runner.Name, scenarioFailures)
	}
	fmt.Fprintf(&builder, "readonly_directory_checks=%d\n", countScenarioRows(rows, scenarioReadOnlyJournalDirectory))
	fmt.Fprintf(&builder, "truncated_corrupt_checks=%d\n", countScenarioRows(rows, scenarioTruncatedCorruptJournalTail))
	fmt.Fprintf(&builder, "writer_lock_checks=%d\n", countScenarioRows(rows, scenarioWriterLockBusy))
	fmt.Fprintf(&builder, "clock_rollback_checks=%d\n", countScenarioRows(rows, scenarioClockRollback))
	fmt.Fprintf(&builder, "backup_restore_checks=%d\n", countScenarioRows(rows, scenarioBackupRestore))
	fmt.Fprintf(&builder, "compaction_checks=%d\n", countScenarioRows(rows, scenarioCompaction))
	fmt.Fprintf(&builder, "restart_recovery_checks=%d\n", countScenarioRows(rows, scenarioRestartRecovery))
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "repeat_matches=%t\n", repeatMatches)
	fmt.Fprintf(&builder, "criteria=%s\n", criteria)
	return []byte(builder.String())
}

func countScenarioRows(rows []metricRow, scenario string) int {
	count := 0
	for _, row := range rows {
		if row.Scenario == scenario {
			count++
		}
	}
	return count
}

func parentDirectory(path string) string {
	return filepath.Dir(path)
}
