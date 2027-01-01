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
	frozenCSVSHA256     = "8a42b904747b00630dce1d02de1d067bab9245ee49632347d21701efd136402a"
	frozenSummarySHA256 = "398f734557f4aa945a12dc68388b14e99b34092d14791feed59499c1373f2250"
	expectedRowCount    = 288
	expectedScenario    = 6
	expectedArms        = 28
)

func TestActiveCapacityLedgerDeterminismAndPins(t *testing.T) {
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
	checkedInCSV, err := os.ReadFile(filepath.Join("active-capacity-ledger.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-capacity-ledger.csv")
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
		"runner=experiments/active-capacity-ledger\n",
		"evidence_class=deterministic_model\n",
		"claim_grade=false\n",
		"seed=20270101\n",
		"trials_per_scenario=3\n",
		"scenarios=6\n",
		"arms=28\n",
		"rows=288\n",
		"checks=288\n",
		"failures=0\n",
		"ledger_verify_ok=3\n",
		"replay_reported=12\n",
		"fenced_rejected=3\n",
		"pending_tenant_gap_reported=6\n",
		"quota_region_isolated=3\n",
		"criteria=pass\n",
	} {
		if !strings.Contains(string(summaryData), want) {
			t.Fatalf("summary missing %q", want)
		}
	}

	assertCapacityMetric(t, firstRows, scenarioIdentifiers, armQuotaRegion, "supply_accounts_distinct", 1)
	assertCapacityMetric(t, firstRows, scenarioIdentifiers, armColonKeys, "region_a_b_reserved", 1)
	assertCapacityMetric(t, firstRows, scenarioReconcile, armPendingOnlyTenant, "reserved_gap_reported", 2)
	assertCapacityMetric(t, firstRows, scenarioReplay, armReserveAfterSettle, "replay_reported", 1)
	assertCapacityMetric(t, firstRows, scenarioReplay, armReserveAfterCompensate, "replay_reported", 1)
	assertCapacityMetric(t, firstRows, scenarioFencing, armStaleEpoch, "rejected_as_fenced", 1)
	assertCapacityMetric(t, firstRows, scenarioFencing, armReplayBeforeFencing, "replay_accepted_before_fencing", 1)
}

func assertCapacityMetric(t *testing.T, rows []metricRow, scenario, arm, metric string, expected int64) {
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
