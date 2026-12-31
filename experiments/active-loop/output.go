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
	"arm",
	"trial",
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
			strconv.Itoa(row.Trial),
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

	prematureReleaseTimer := sumMetric(rows, scenarioPodDelete, armTimerOnly, "premature_release_before_device_release")
	prematureReuseTimer := sumMetric(rows, scenarioPodDelete, armTimerOnly, "premature_reuse_admitted")
	prematureReleaseEvidence := sumMetric(rows, scenarioPodDelete, armEvidenceGated, "premature_release_before_device_release")
	prematureReuseEvidence := sumMetric(rows, scenarioPodDelete, armEvidenceGated, "premature_reuse_admitted")
	partialEvidenceRejected := sumMetric(rows, scenarioPodDelete, armEvidenceGated, "partial_evidence_rejected")

	concurrentWinners := sumMetric(rows, scenarioConcurrentAdmit, armEvidenceGated, "winner_count") +
		sumMetric(rows, scenarioConcurrentReserve, armEvidenceGated, "winner_count")
	concurrentConflicts := sumMetric(rows, scenarioConcurrentAdmit, armEvidenceGated, "conflict_count") +
		sumMetric(rows, scenarioConcurrentReserve, armEvidenceGated, "conflict_count")
	concurrentUniqueCapacity := sumMetric(rows, scenarioConcurrentAdmit, armEvidenceGated, "unique_capacity") +
		sumMetric(rows, scenarioConcurrentReserve, armEvidenceGated, "unique_capacity")

	evidenceMissingRejected := sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "missing_evidence_rejected")
	evidencePartialRejected := sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "partial_pod_gone_evidence_rejected") +
		sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "partial_device_released_evidence_rejected")
	evidenceWrongIdentityRejected := sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "wrong_pod_uid_evidence_rejected") +
		sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "wrong_lease_id_evidence_rejected") +
		sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "wrong_card_id_evidence_rejected") +
		sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "wrong_node_evidence_rejected")
	evidenceUnauthorizedRejected := sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "owner_evidence_rejected") +
		sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "unauthenticated_evidence_rejected")
	evidenceObserverCreateRejected := sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "observer_create_route_rejected")
	evidenceReplayIdempotent := sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "replay_same_request_id_accepted")
	capacityReturnedOnce := sumMetric(rows, scenarioEvidenceValidation, armEvidenceGated, "capacity_returned_once")

	telemetryRejections := sumMetric(rows, scenarioTelemetryFreshness, armEvidenceGated, "stale_reserve_rejected") +
		sumMetric(rows, scenarioTelemetryFreshness, armEvidenceGated, "future_reserve_rejected") +
		sumMetric(rows, scenarioTelemetryFreshness, armEvidenceGated, "stale_activation_rejected") +
		sumMetric(rows, scenarioTelemetryFreshness, armEvidenceGated, "future_activation_rejected")

	restartRecovered := sumMetric(rows, scenarioJournalRestart, armEvidenceGated, "active_lease_recovered_after_restart")
	restartTimerReclaim := sumMetric(rows, scenarioJournalRestart, armEvidenceGated, "restart_timer_reclaim_count")
	restartReleaseAfterEvidence := sumMetric(rows, scenarioJournalRestart, armEvidenceGated, "observer_release_accepted_after_restart")

	admissionOutageRejected := sumMetric(rows, scenarioAdmissionOutage, armEvidenceGated, "reserve_during_card_outage_rejected")
	activationOutageRejected := sumMetric(rows, scenarioAdmissionOutage, armEvidenceGated, "activation_during_card_outage_rejected")
	replayDuringOutage := sumMetric(rows, scenarioAdmissionOutage, armEvidenceGated, "create_replay_during_card_outage_accepted")

	leaseFeedOutageFilter := sumMetric(rows, scenarioLeaseFeedOutage, armEvidenceGated, "filter_outage_fail_closed")
	leaseFeedOutagePrioritize := sumMetric(rows, scenarioLeaseFeedOutage, armEvidenceGated, "prioritize_outage_fail_closed")

	overlaySelfExclusion := sumMetric(rows, scenarioLeaseOverlay, armEvidenceGated, "self_exclusion_admitted")
	overlayOtherRespected := sumMetric(rows, scenarioLeaseOverlay, armEvidenceGated, "other_lease_overlay_respected")
	overlayConcurrentAdmitted := sumMetric(rows, scenarioLeaseOverlay, armEvidenceGated, "concurrent_filter_admitted")

	leaseagentBlocked := sumMetric(rows, scenarioLeaseagentEvidence, armEvidenceGated, "blocked_without_device_release")
	leaseagentComplete := sumMetric(rows, scenarioLeaseagentEvidence, armEvidenceGated, "complete_accepted_by_admission")

	criteria := "pass"
	if failures != 0 || !repeatMatches {
		criteria = "fail"
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-loop\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClassSyntheticFunctional)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "trials_per_scenario=%d\n", trialsPerScenario)
	fmt.Fprintf(&builder, "concurrency_pods=%d\n", concurrencyPodCount)
	fmt.Fprintf(&builder, "scenarios=%d\n", len(scenarioRunners()))
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	fmt.Fprintf(&builder, "timer_arm_require_freshness=%t\n", timerArmRequireFreshness)
	fmt.Fprintf(&builder, "timer_arm_require_fresh_activation=%t\n", timerArmRequireFreshActivation)
	fmt.Fprintf(&builder, "timer_arm_named_callers=%t\n", timerArmNamedCallers)
	fmt.Fprintf(&builder, "timer_arm_require_terminal_evidence=%t\n", timerArmRequireTerminalEvidence)
	fmt.Fprintf(&builder, "timer_arm_active_identity_policy=%t\n", timerArmActiveIdentityPolicy)
	fmt.Fprintf(&builder, "evidence_arm_require_freshness=%t\n", evidenceArmRequireFreshness)
	fmt.Fprintf(&builder, "evidence_arm_require_fresh_activation=%t\n", evidenceArmRequireFreshActivation)
	fmt.Fprintf(&builder, "evidence_arm_named_callers=%t\n", evidenceArmNamedCallers)
	fmt.Fprintf(&builder, "evidence_arm_require_terminal_evidence=%t\n", evidenceArmRequireTerminalEvidence)
	fmt.Fprintf(&builder, "evidence_arm_active_identity_policy=%t\n", evidenceArmActiveIdentityPolicy)
	fmt.Fprintf(&builder, "matched_control_non_evidence_configuration=%t\n",
		timerArmRequireFreshness == evidenceArmRequireFreshness &&
			timerArmRequireFreshActivation == evidenceArmRequireFreshActivation &&
			timerArmNamedCallers == evidenceArmNamedCallers)
	fmt.Fprintf(&builder, "premature_release_timer_only=%d\n", prematureReleaseTimer)
	fmt.Fprintf(&builder, "premature_reuse_timer_only=%d\n", prematureReuseTimer)
	fmt.Fprintf(&builder, "premature_release_evidence_gated=%d\n", prematureReleaseEvidence)
	fmt.Fprintf(&builder, "premature_reuse_evidence_gated=%d\n", prematureReuseEvidence)
	fmt.Fprintf(&builder, "partial_evidence_rejected_evidence_gated=%d\n", partialEvidenceRejected)
	fmt.Fprintf(&builder, "concurrent_winner_total=%d\n", concurrentWinners)
	fmt.Fprintf(&builder, "concurrent_conflict_total=%d\n", concurrentConflicts)
	fmt.Fprintf(&builder, "concurrent_unique_capacity_trials=%d\n", concurrentUniqueCapacity)
	fmt.Fprintf(&builder, "evidence_missing_rejected=%d\n", evidenceMissingRejected)
	fmt.Fprintf(&builder, "evidence_partial_rejected=%d\n", evidencePartialRejected)
	fmt.Fprintf(&builder, "evidence_wrong_identity_rejected=%d\n", evidenceWrongIdentityRejected)
	fmt.Fprintf(&builder, "evidence_unauthorized_rejected=%d\n", evidenceUnauthorizedRejected)
	fmt.Fprintf(&builder, "observer_create_route_rejected=%d\n", evidenceObserverCreateRejected)
	fmt.Fprintf(&builder, "evidence_replay_idempotent=%d\n", evidenceReplayIdempotent)
	fmt.Fprintf(&builder, "capacity_returned_once=%d\n", capacityReturnedOnce)
	fmt.Fprintf(&builder, "telemetry_rejections=%d\n", telemetryRejections)
	fmt.Fprintf(&builder, "journal_restart_recovered=%d\n", restartRecovered)
	fmt.Fprintf(&builder, "journal_restart_timer_reclaim_total=%d\n", restartTimerReclaim)
	fmt.Fprintf(&builder, "journal_restart_release_after_evidence=%d\n", restartReleaseAfterEvidence)
	fmt.Fprintf(&builder, "admission_outage_reserve_rejected=%d\n", admissionOutageRejected)
	fmt.Fprintf(&builder, "admission_outage_activation_rejected=%d\n", activationOutageRejected)
	fmt.Fprintf(&builder, "admission_outage_replay_accepted=%d\n", replayDuringOutage)
	fmt.Fprintf(&builder, "lease_feed_outage_filter_fail_closed=%d\n", leaseFeedOutageFilter)
	fmt.Fprintf(&builder, "lease_feed_outage_prioritize_fail_closed=%d\n", leaseFeedOutagePrioritize)
	fmt.Fprintf(&builder, "overlay_self_exclusion_admitted=%d\n", overlaySelfExclusion)
	fmt.Fprintf(&builder, "overlay_other_lease_respected=%d\n", overlayOtherRespected)
	fmt.Fprintf(&builder, "overlay_concurrent_filter_admitted=%d\n", overlayConcurrentAdmitted)
	fmt.Fprintf(&builder, "leaseagent_blocked_without_release=%d\n", leaseagentBlocked)
	fmt.Fprintf(&builder, "leaseagent_complete_accepted=%d\n", leaseagentComplete)
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "repeat_matches=%t\n", repeatMatches)
	fmt.Fprintf(&builder, "criteria=%s\n", criteria)
	return []byte(builder.String())
}

func parentDirectory(path string) string {
	return filepath.Dir(path)
}
