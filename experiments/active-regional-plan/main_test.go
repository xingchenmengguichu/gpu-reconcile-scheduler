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
	frozenCSVSHA256     = "1488aa41e995091a200d06ba09fff01c38b4a9982782bd36ea8b561cb8aa7545"
	frozenSummarySHA256 = "50fad8883b390294e7063487c01b3cda3e98b934aa7ef0d3821364c114f086e4"
	expectedRowCount    = 174
	expectedScenario    = 5
	expectedArms        = 13
)

func TestActiveRegionalPlanDeterminismAndPins(t *testing.T) {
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
	checkedInCSV, err := os.ReadFile(filepath.Join("active-regional-plan.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-regional-plan.csv")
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
		"runner=experiments/active-regional-plan\n",
		"evidence_class=deterministic_model\n",
		"claim_grade=false\n",
		"seed=20270101\n",
		"trials_per_scenario=3\n",
		"scenarios=5\n",
		"arms=13\n",
		"rows=174\n",
		"checks=174\n",
		"failures=0\n",
		"happy_deliveries=3\n",
		"epoch_sync_compensations=3\n",
		"lost_result_converged=3\n",
		"partitioned_release_converged=3\n",
		"overflow_rejected=3\n",
		"criteria=pass\n",
	} {
		if !strings.Contains(string(summaryData), want) {
			t.Fatalf("summary missing %q", want)
		}
	}

	assertRegionalMetric(t, firstRows, scenarioHappy, armHappyPath, "delivered", 1)
	assertRegionalMetric(t, firstRows, scenarioRejections, armStaleEpochAfterSync, "compensation_verified", 1)
	assertRegionalMetric(t, firstRows, scenarioRecovery, armLostResult, "converged", 1)
	assertRegionalMetric(t, firstRows, scenarioRecovery, armPartitionedRelease, "converged", 1)
	assertRegionalMetric(t, firstRows, scenarioBounds, armPlanIDOversized, "rejected", 1)
	assertRegionalMetric(t, firstRows, scenarioBounds, armLeaseIDOversized, "rejected", 1)
	assertRegionalMetric(t, firstRows, scenarioBounds, armCapacityOverflow, "overflow_rejected", 1)
	assertRegionalMetric(t, firstRows, scenarioEvidenceReport, armReleaseEvidenceCopy, "replay_evidence_intact", 1)
	assertRegionalMetric(t, firstRows, scenarioEvidenceReport, armReportDeterministic, "report_order", 1)
}

func assertRegionalMetric(t *testing.T, rows []metricRow, scenario, arm, metric string, expected int64) {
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
