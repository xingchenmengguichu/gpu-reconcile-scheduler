package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

var resultHeader = []string{
	"scenario",
	"arm",
	"size",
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
			row.Arm,
			strconv.Itoa(row.Size),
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

func scenarioCounts(rows []metricRow) (map[string]int, map[string]int) {
	checks := make(map[string]int)
	failures := make(map[string]int)
	for _, row := range rows {
		checks[row.Scenario]++
		if !row.Pass {
			failures[row.Scenario]++
		}
	}
	return checks, failures
}

func renderSummary(rows []metricRow, csvData []byte, repeatMatches bool) []byte {
	failures := failedCheckCount(rows)
	digest := sha256.Sum256(csvData)
	criteria := "pass"
	if failures != 0 || !repeatMatches {
		criteria = "fail"
	}
	checks, scenarioFailures := scenarioCounts(rows)
	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-optimization\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClassOptimization)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "scenarios=3\n")
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	for _, scenario := range []string{scenarioCatalogIndex, scenarioOperations, scenarioLedgerReplay} {
		fmt.Fprintf(&builder, "scenario_%s_checks=%d\n", scenario, checks[scenario])
		fmt.Fprintf(&builder, "scenario_%s_failures=%d\n", scenario, scenarioFailures[scenario])
	}
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "repeat_matches=%t\n", repeatMatches)
	fmt.Fprintf(&builder, "criteria=%s\n", criteria)
	return []byte(builder.String())
}
