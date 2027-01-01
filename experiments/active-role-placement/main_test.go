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
	frozenCSVSHA256     = "e61f88cfb05ee03c91afde6a717f1074935726a8f0a05d7c01208caf19569e2d"
	frozenSummarySHA256 = "741fa6230d56aedc6bff241dfede30a27635a8599de354c0e0b32637759357aa"
	expectedRowCount    = 135
	expectedScenario    = 4
	expectedArms        = 17
)

func TestActiveRolePlacementDeterminismAndPins(t *testing.T) {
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
	checkedInCSV, err := os.ReadFile(filepath.Join("active-role-placement.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-role-placement.csv")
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
		"runner=experiments/active-role-placement\n",
		"evidence_class=deterministic_model\n",
		"claim_grade=false\n",
		"seed=20270101\n",
		"trials_per_scenario=3\n",
		"scenarios=4\n",
		"arms=17\n",
		"rows=135\n",
		"checks=135\n",
		"failures=0\n",
		"deterministic_pairs=3\n",
		"nvlink_pairs=3\n",
		"distinct_card_members=3\n",
		"hold_released=3\n",
		"auto_released=3\n",
		"half_groups_held=3\n",
		"criteria=pass\n",
	} {
		if !strings.Contains(string(summaryData), want) {
			t.Fatalf("summary missing %q", want)
		}
	}

	assertRoleMetric(t, firstRows, scenarioPairable, armNVLinkFilter, "nvlink_link", 1)
	assertRoleMetric(t, firstRows, scenarioPairable, armBacktrackingPair, "pair_two_on_large_cards", 1)
	assertRoleMetric(t, firstRows, scenarioRejections, armCardReuseRejected, "card_reuse_rejected", 1)
	assertRoleMetric(t, firstRows, scenarioRejections, armDecodeMemberNamed, "decode_member_named", 1)
	assertRoleMetric(t, firstRows, scenarioLifecycle, armHoldForOperator, "compensated_release", 1)
	assertRoleMetric(t, firstRows, scenarioLifecycle, armReleaseAll, "automatic_release", 1)
	assertRoleMetric(t, firstRows, scenarioLifecycle, armHalfGroupHeld, "capacity_held", 1)
	assertRoleMetric(t, firstRows, scenarioLifecycleReject, armMissingRequestID, "fail_without_request_id", 1)
}

func assertRoleMetric(t *testing.T, rows []metricRow, scenario, arm, metric string, expected int64) {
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
