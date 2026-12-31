package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	frozenCSVSHA256     = "b7e63762c6e22879823f8e15ff258f43c6f78895b0d9cb60fc5e94500630a803"
	frozenSummarySHA256 = "7838a45344a09cac20014d396a3d9a63de161aa4fb3e8f0dbcacd3f44cedac75"
	expectedRowCount    = 500
)

func TestActiveLoopDeterminismAndPins(t *testing.T) {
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
	checkedInCSV, err := os.ReadFile(filepath.Join("active-loop.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-loop.csv")
	}
	if len(firstRows) != expectedRowCount {
		t.Fatalf("row count = %d, want %d", len(firstRows), expectedRowCount)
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
	if !strings.Contains(string(summaryData), "evidence_class=synthetic_functional\n") ||
		!strings.Contains(string(summaryData), "claim_grade=false\n") {
		t.Fatal("summary does not state the synthetic_functional claim_grade=false boundary")
	}
	for _, line := range []string{
		"timer_arm_require_freshness=true\n",
		"timer_arm_require_fresh_activation=true\n",
		"timer_arm_named_callers=true\n",
		"timer_arm_require_terminal_evidence=false\n",
		"timer_arm_active_identity_policy=false\n",
		"evidence_arm_require_freshness=true\n",
		"evidence_arm_require_fresh_activation=true\n",
		"evidence_arm_named_callers=true\n",
		"evidence_arm_require_terminal_evidence=true\n",
		"evidence_arm_active_identity_policy=true\n",
		"matched_control_non_evidence_configuration=true\n",
	} {
		if !strings.Contains(string(summaryData), line) {
			t.Fatalf("summary does not record matched-control line %q", strings.TrimSpace(line))
		}
	}
	if failedCheckCount(firstRows) != 0 {
		t.Fatalf("failed check count = %d, want 0", failedCheckCount(firstRows))
	}

	assertMetricSum(t, firstRows, scenarioPodDelete, armTimerOnly, "premature_release_before_device_release", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioPodDelete, armTimerOnly, "premature_reuse_admitted", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioPodDelete, armEvidenceGated, "premature_release_before_device_release", 0)
	assertMetricSum(t, firstRows, scenarioPodDelete, armEvidenceGated, "premature_reuse_admitted", 0)
	assertMetricSum(t, firstRows, scenarioPodDelete, armEvidenceGated, "reuse_rejected_while_device_unreleased", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioPodDelete, armEvidenceGated, "partial_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioPodDelete, armEvidenceGated, "release_after_device_observed", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioPodDelete, armEvidenceGated, "capacity_reusable_after_evidence_release", trialsPerScenario)

	concurrentWinners := sumMetric(firstRows, scenarioConcurrentAdmit, armEvidenceGated, "winner_count") +
		sumMetric(firstRows, scenarioConcurrentReserve, armEvidenceGated, "winner_count")
	if want := int64(2 * trialsPerScenario); concurrentWinners != want {
		t.Fatalf("concurrent winner total = %d, want %d", concurrentWinners, want)
	}
	concurrentConflicts := sumMetric(firstRows, scenarioConcurrentAdmit, armEvidenceGated, "conflict_count") +
		sumMetric(firstRows, scenarioConcurrentReserve, armEvidenceGated, "conflict_count")
	if want := int64(2 * trialsPerScenario * (concurrencyPodCount - 1)); concurrentConflicts != want {
		t.Fatalf("concurrent conflict total = %d, want %d", concurrentConflicts, want)
	}
	concurrentUnique := sumMetric(firstRows, scenarioConcurrentAdmit, armEvidenceGated, "unique_capacity") +
		sumMetric(firstRows, scenarioConcurrentReserve, armEvidenceGated, "unique_capacity")
	if want := int64(2 * trialsPerScenario); concurrentUnique != want {
		t.Fatalf("concurrent unique capacity trials = %d, want %d", concurrentUnique, want)
	}

	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "missing_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "partial_pod_gone_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "partial_device_released_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "wrong_pod_uid_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "wrong_lease_id_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "wrong_card_id_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "wrong_node_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "future_observation_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "pre_activation_observation_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "owner_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "unauthenticated_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "observer_create_route_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "observer_complete_accepted", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "observer_recorded_as_observed_by", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "replay_same_request_id_accepted", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "replay_revision_unchanged", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "duplicate_new_request_id_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "duplicate_revision_unchanged", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioEvidenceValidation, armEvidenceGated, "capacity_returned_once", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "stale_reserve_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "future_reserve_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "rejected_reserves_created_no_lease", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "stale_activation_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "future_activation_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "pending_lease_unchanged_after_stale_activation", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "revision_unchanged_after_stale_activation", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "pending_lease_unchanged_after_future_activation", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "revision_unchanged_after_future_activation", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTelemetryFreshness, armEvidenceGated, "fresh_activation_accepted", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "journal_policy_recovered", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "active_lease_recovered_after_restart", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "live_lease_count_after_restart", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "capacity_still_occupied_after_restart", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "restart_timer_reclaim_count", 0)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "active_not_timer_reclaimed_after_restart", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "restart_release_requires_evidence", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "observer_release_accepted_after_restart", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "capacity_returned_after_restart_evidence", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "restart_capacity_returned_once", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioJournalRestart, armEvidenceGated, "released_state_persisted_after_restart", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "reserve_during_card_outage_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "rejected_reserve_created_no_lease", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "activation_during_card_outage_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "pending_unchanged_during_card_outage", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "revision_unchanged_during_card_outage", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "create_replay_during_card_outage_accepted", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "replay_revision_unchanged_during_card_outage", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioAdmissionOutage, armEvidenceGated, "activation_after_card_outage_accepted", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioLeaseFeedOutage, armEvidenceGated, "filter_outage_fail_closed", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseFeedOutage, armEvidenceGated, "prioritize_outage_fail_closed", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseFeedOutage, armEvidenceGated, "invalid_feed_fail_closed", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseFeedOutage, armEvidenceGated, "cpu_pod_admitted_during_lease_outage", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioLeaseOverlay, armEvidenceGated, "read_only_live_leases_view_count", 2*trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseOverlay, armEvidenceGated, "own_lease_visible_in_live_view", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseOverlay, armEvidenceGated, "self_exclusion_admitted", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseOverlay, armEvidenceGated, "other_lease_overlay_respected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseOverlay, armEvidenceGated, "concurrent_filter_admitted", int64(trialsPerScenario*concurrencyPodCount))

	assertMetricSum(t, firstRows, scenarioLeaseagentEvidence, armEvidenceGated, "blocked_without_device_release", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseagentEvidence, armEvidenceGated, "owner_deferred_terminal_action_absent", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseagentEvidence, armEvidenceGated, "evidence_ready_after_device_release", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseagentEvidence, armEvidenceGated, "evidence_identity_matches_lease", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseagentEvidence, armEvidenceGated, "complete_accepted_by_admission", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseagentEvidence, armEvidenceGated, "no_duplicate_action_after_resolve", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioLeaseagentEvidence, armEvidenceGated, "live_lease_count_after_complete", 0)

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
		if record[3] != evidenceClassSyntheticFunctional {
			t.Fatalf("CSV row %d evidence_class = %q, want %q", rowIndex+1, record[3], evidenceClassSyntheticFunctional)
		}
		if record[7] != "true" {
			t.Fatalf("CSV row %d pass = %q, want true", rowIndex+1, record[7])
		}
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
	csvPath := filepath.Join(directory, "nested", "active-loop.csv")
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

func TestTimerBaselineMatchesActiveFreshnessControls(t *testing.T) {
	clock := newFakeClock(logicalStartMillis)
	source := newDeterministicCardSource()
	timerEnvironment, err := newTimerOnlyAdmissionEnvironment(clock, source)
	if err != nil {
		t.Fatal(err)
	}
	defer timerEnvironment.close()
	if timerEnvironment.store.ActivePolicy() {
		t.Fatal("timer baseline unexpectedly enabled the active identity policy")
	}
	if timerEnvironment.store.RequireTerminalEvidence() {
		t.Fatal("timer baseline unexpectedly requires terminal evidence")
	}

	activeEnvironment, err := newActiveAdmissionEnvironment(clock, source)
	if err != nil {
		t.Fatal(err)
	}
	defer activeEnvironment.close()
	if !activeEnvironment.store.ActivePolicy() {
		t.Fatal("evidence-gated arm did not enable the active identity policy")
	}
	if !activeEnvironment.store.RequireTerminalEvidence() {
		t.Fatal("evidence-gated arm did not require terminal evidence")
	}

	prefix := "timer-baseline-freshness"
	pending, err := reservePendingLease(timerEnvironment, "pod-timer-freshness", prefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := bindPendingLease(timerEnvironment, pending.leaseID, "uid-timer-freshness", prefix); err != nil {
		t.Fatal(err)
	}
	source.SetMeasuredOffset(-(telemetryMaxAgeMillis + 1))
	response, err := sendAdmissionRequest(timerEnvironment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   pending.leaseID,
		RequestID: prefix + "-activate-stale",
	}, ownerCallerToken)
	if err != nil {
		t.Fatal(err)
	}
	if !responseHasErrorCode(response, http.StatusConflict, admission.ErrorCodeActivationRejected) {
		t.Fatalf("timer baseline stale activation status = %d body %s, want 409 activation_rejected",
			response.statusCode, string(response.body))
	}
	unchanged, found := timerEnvironment.store.Manager().Get(pending.leaseID)
	if !found || unchanged.State != model.LeasePending || unchanged.ActivationMillis != 0 {
		t.Fatalf("timer baseline pending lease changed after stale activation: found=%v lease=%+v", found, unchanged)
	}
}

func assertMetricSum(t *testing.T, rows []metricRow, scenario, arm, metric string, expected int64) {
	t.Helper()
	if got := sumMetric(rows, scenario, arm, metric); got != expected {
		t.Fatalf("%s/%s %s sum = %d, want %d", scenario, arm, metric, got, expected)
	}
}
