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
	frozenCSVSHA256       = "617e9637ad1d29f24066c52d3058ff122b8f9a1afb4622537a69a2bc911b0707"
	frozenSummarySHA256   = "64537a36eb9ad4187961e660c721e7f7191e062e1834d77e16dabb8c8631c214"
	expectedRowCount      = 270
	expectedScenarioCount = 7
)

func TestActiveLifecycleDeterminismAndPins(t *testing.T) {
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
	checkedInCSV, err := os.ReadFile(filepath.Join("active-lifecycle.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-lifecycle.csv")
	}
	if len(firstRows) != expectedRowCount {
		t.Fatalf("row count = %d, want %d", len(firstRows), expectedRowCount)
	}
	if len(scenarioRunners()) != expectedScenarioCount {
		t.Fatalf("scenario count = %d, want %d", len(scenarioRunners()), expectedScenarioCount)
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
		"runner=experiments/active-lifecycle\n",
		"evidence_class=deterministic_lifecycle\n",
		"claim_grade=false\n",
		"seed=20270101\n",
		"scenarios=7\n",
		"rows=270\n",
		"checks=270\n",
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
	assertLifecycleMetric(t, firstRows, scenarioTransitionMatrix, "pending_bound/activate", "accepted_value", 1)
	assertLifecycleMetric(t, firstRows, scenarioTransitionMatrix, "pending_unbound/activate", "accepted_value", 0)
	assertLifecycleMetric(t, firstRows, scenarioTransitionMatrix, "active/complete", "accepted_value", 1)
	assertLifecycleMetric(t, firstRows, scenarioTransitionMatrix, "released/complete", "accepted_value", 0)
	assertLifecycleMetric(t, firstRows, scenarioTransitionMatrix, "pending_unbound/reclaim", "accepted_value", 1)
	assertLifecycleMetric(t, firstRows, scenarioTransitionMatrix, "active/reclaim", "accepted_value", 0)
	assertLifecycleMetric(t, firstRows, scenarioEvidenceGate, "valid", "accepted_value", 1)
	assertLifecycleMetric(t, firstRows, scenarioEvidenceGate, "valid", "capacity_returned_mib", 1024)
	assertLifecycleMetric(t, firstRows, scenarioEvidenceGate, "valid/duplicate_terminal", "rejected", 1)
	assertLifecycleMetric(t, firstRows, scenarioEvidenceGate, "missing_pod_gone", "accepted_value", 0)
	assertLifecycleMetric(t, firstRows, scenarioEvidenceGate, "stale_evidence", "accepted_value", 0)
	assertLifecycleMetric(t, firstRows, scenarioReplayRestart, "restart", "state_released", 1)
	assertLifecycleMetric(t, firstRows, scenarioReplayRestart, "restart", "strict_policy_preserved", 1)
	assertLifecycleMetric(t, firstRows, scenarioReplayRestart, "compaction", "compacted_request_rejected", 1)
	assertLifecycleMetric(t, firstRows, scenarioConcurrent, "complete_race", "successes", 1)
	assertLifecycleMetric(t, firstRows, scenarioConcurrent, "complete_race", "capacity_returned_mib", 1024)
	assertLifecycleMetric(t, firstRows, scenarioRoleGroupLedger, "role_group", "all_evidence_hold_policy_holds_capacity", 1)
	assertLifecycleMetric(t, firstRows, scenarioRoleGroupLedger, "role_group", "compensate_releases_once", 1)
	assertLifecycleMetric(t, firstRows, scenarioRoleGroupLedger, "capacity_ledger", "free_cards_after_release", 2)
	assertLifecycleMetric(t, firstRows, scenarioRoleGroupLedger, "capacity_ledger", "compensate_replay_idempotent", 1)
	assertLifecycleMetric(t, firstRows, scenarioRoleGroupLedger, "capacity_ledger", "free_cards_after_compensate", 2)
	assertLifecycleMetric(t, firstRows, scenarioRoleGroupLedger, "capacity_ledger", "ledger_verifies_after_compensate", 1)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "setup", "active_leases", 3)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "setup", "distinct_cards", 3)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "setup", "distinct_nodes", 2)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "catalog_before", "entries", 3)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "catalog_before", "distinct_zones", 2)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "release_card_a", "duplicate_release_rejected", 1)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "release_card_a", "capacity_returned_mib", 1024)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "release_card_a", "other_active_leases", 2)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "catalog_after", "card_a_lease_memory_mib", 0)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "restart", "live_leases", 2)
	assertLifecycleMetric(t, firstRows, scenarioMulticardZone, "restart", "released_state_preserved", 1)
	for _, arm := range []string{rollbackArmClaimFailed, rollbackArmActivateFail, rollbackArmBindConflict, rollbackArmDuplicate} {
		assertLifecycleMetric(t, firstRows, scenarioDRARollback, arm, "rollback_aborted", 1)
		assertLifecycleMetric(t, firstRows, scenarioDRARollback, arm, "live_leases_after_rollback", 0)
		assertLifecycleMetric(t, firstRows, scenarioDRARollback, arm, "card_selectable_after_rollback", 1)
	}
	assertLifecycleMetric(t, firstRows, scenarioDRARollback, rollbackArmActivateFail, "activation_rejected_without_pod_uid", 1)
	assertLifecycleMetric(t, firstRows, scenarioDRARollback, rollbackArmBindConflict, "conflicting_bind_rejected", 1)
	assertLifecycleMetric(t, firstRows, scenarioDRARollback, rollbackArmDuplicate, "duplicate_claim_rejected", 1)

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
		if record[2] != evidenceClassLifecycle || record[6] != "true" {
			t.Fatalf("CSV row %d = %v", rowIndex+1, record)
		}
	}
}

func assertLifecycleMetric(t *testing.T, rows []metricRow, scenario, caseName, metric string, expected int64) {
	t.Helper()
	for _, row := range rows {
		if row.Scenario == scenario && row.Case == caseName && row.Metric == metric {
			if row.Observed != expected || row.Expected != expected || !row.Pass {
				t.Fatalf("%s/%s %s = observed %d expected %d pass %t, want %d",
					scenario, caseName, metric, row.Observed, row.Expected, row.Pass, expected)
			}
			return
		}
	}
	t.Fatalf("%s/%s %s is missing", scenario, caseName, metric)
}

func TestWriteLifecycleArtifacts(t *testing.T) {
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
	csvPath := filepath.Join(directory, "nested", "active-lifecycle.csv")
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
