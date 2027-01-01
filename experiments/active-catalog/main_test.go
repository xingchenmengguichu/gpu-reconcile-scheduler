package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	frozenCSVSHA256     = "a559360a985b81e8db2dc7a7b26dd67a2ca5599c4d3dd61c0b1e28e58b1f62e3"
	frozenSummarySHA256 = "45f5e90912104158606906b806bb2564b29abeca719fc2980364f54c1460e5d0"
	expectedRowCount    = 153
	expectedScenario    = 5
	expectedArms        = 22
)

func TestActiveCatalogDeterminismAndPins(t *testing.T) {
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
		t.Fatalf("CSV SHA-256 = %s, want %s", got, frozenCSVSHA256)
	}
	checkedInCSV, err := os.ReadFile(filepath.Join("active-catalog.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-catalog.csv")
	}
	if len(firstRows) != expectedRowCount {
		t.Fatalf("row count = %d, want %d", len(firstRows), expectedRowCount)
	}
	if len(scenarioRunners()) != expectedScenario {
		t.Fatalf("scenario count = %d, want %d", len(scenarioRunners()), expectedScenario)
	}
	if countArms() != expectedArms {
		t.Fatalf("arm count = %d, want %d", countArms(), expectedArms)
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
		"runner=experiments/active-catalog\n",
		"evidence_class=deterministic_model\n",
		"claim_grade=false\n",
		"seed=20270101\n",
		"trials_per_scenario=3\n",
		"scenarios=5\n",
		"arms=22\n",
		"rows=153\n",
		"checks=153\n",
		"failures=0\n",
		"fresh_ok=3\n",
		"static_ok=3\n",
		"conflicts_detected=3\n",
		"delimiter_order_invariant=3\n",
		"orphan_resources_reported=6\n",
		"criteria=pass\n",
	} {
		if !strings.Contains(string(summaryData), want) {
			t.Fatalf("summary missing %q", want)
		}
	}

	assertCatalogMetric(t, firstRows, scenarioFresh, armDeclaredMeasured, "fresh_ok", 1)
	assertCatalogMetric(t, firstRows, scenarioFresh, armStaticDeclared, "static_ok", 1)
	assertCatalogMetric(t, firstRows, scenarioStaleness, armStaleMeasured, "status_stale", 1)
	assertCatalogMetric(t, firstRows, scenarioConflicts, armIdentityMismatch, "identity_conflict", 1)
	assertCatalogMetric(t, firstRows, scenarioConflicts, armDuplicateAcrossViews, "duplicate_uuid_diffs", 2)
	assertCatalogMetric(t, firstRows, scenarioConflicts, armDelimiterCollision, "order_invariant", 1)
	assertCatalogMetric(t, firstRows, scenarioConflicts, armEpochSupersedes, "newer_epoch_selected", 6144)
	assertCatalogMetric(t, firstRows, scenarioLeases, armMeasuredExceedsLease, "measured_exceeds_lease", 2)
	assertCatalogMetric(t, firstRows, scenarioLeases, armOrphanSlicesOnly, "orphan_slices", 1)
	assertCatalogMetric(t, firstRows, scenarioValidation, armInvalidConfig, "config_rejected", 1)
}

func assertCatalogMetric(t *testing.T, rows []metricRow, scenario, arm, metric string, expected int64) {
	t.Helper()
	found := false
	for _, row := range rows {
		if row.Scenario != scenario || row.Arm != arm || row.Metric != metric {
			continue
		}
		found = true
		if row.Observed != expected || row.Expected != expected || !row.Pass {
			t.Fatalf("%s/%s/%s = %+v, want %d", scenario, arm, metric, row, expected)
		}
	}
	if !found {
		t.Fatalf("metric %s/%s/%s not found", scenario, arm, metric)
	}
}
