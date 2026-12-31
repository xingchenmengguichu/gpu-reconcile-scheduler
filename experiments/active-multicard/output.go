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
	criteria := "pass"
	if failures != 0 || !repeatMatches {
		criteria = "fail"
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-multicard\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClassDeterministicModel)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "trials_per_scenario=%d\n", trialsPerScenario)
	fmt.Fprintf(&builder, "scenarios=%d\n", len(scenarioRunners()))
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	fmt.Fprintf(&builder, "selected_card_zero_total=%d\n",
		sumMetric(rows, scenarioTwoCardSelection, armBalancedCards, "selected_card_zero"))
	fmt.Fprintf(&builder, "capacity_oversized_rejected_total=%d\n",
		sumMetric(rows, scenarioCapacityLimit, armOversizedRequest, "request_rejected"))
	fmt.Fprintf(&builder, "capacity_boundary_admitted_total=%d\n",
		sumMetric(rows, scenarioCapacityLimit, armBoundaryRequest, "request_admitted"))
	fmt.Fprintf(&builder, "same_card_raw_capacity_picks_occupied_total=%d\n",
		sumMetric(rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "raw_capacity_only_would_pick_card_zero"))
	fmt.Fprintf(&builder, "same_card_second_avoids_occupied_total=%d\n",
		sumMetric(rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "second_avoided_occupied_card_zero"))
	fmt.Fprintf(&builder, "same_card_third_rejected_total=%d\n",
		sumMetric(rows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "third_rejected_all_cards_occupied"))
	fmt.Fprintf(&builder, "risk_stale_card_gate_rejected_total=%d\n",
		sumMetric(rows, scenarioCardRiskDifference, armStaleCard, "stale_card_rejected_by_gate"))
	fmt.Fprintf(&builder, "risk_shortfall_card_gate_rejected_total=%d\n",
		sumMetric(rows, scenarioCardRiskDifference, armMeasuredShortfallCard, "shortfall_card_rejected_by_gate"))
	fmt.Fprintf(&builder, "risk_noisy_card_avoided_total=%d\n",
		sumMetric(rows, scenarioCardRiskDifference, armNoisyCard, "selected_quiet_card_one"))
	fmt.Fprintf(&builder, "rollback_gate_retained_total=%d\n",
		sumMetric(rows, scenarioFailureRollback, armClaimCreateFailure, "gate_retained")+
			sumMetric(rows, scenarioFailureRollback, armBindFailure, "gate_retained")+
			sumMetric(rows, scenarioFailureRollback, armActivationFailure, "gate_retained")+
			sumMetric(rows, scenarioFailureRollback, armGatePatchFailure, "gate_retained"))
	fmt.Fprintf(&builder, "rollback_live_leases_after_total=%d\n",
		sumMetric(rows, scenarioFailureRollback, armClaimCreateFailure, "live_leases_after_outcome")+
			sumMetric(rows, scenarioFailureRollback, armBindFailure, "live_leases_after_outcome")+
			sumMetric(rows, scenarioFailureRollback, armActivationFailure, "live_leases_after_outcome"))
	fmt.Fprintf(&builder, "rollback_card_reselectable_total=%d\n",
		sumMetric(rows, scenarioFailureRollback, armClaimCreateFailure, "card_zero_selectable_after_outcome")+
			sumMetric(rows, scenarioFailureRollback, armBindFailure, "card_zero_selectable_after_outcome")+
			sumMetric(rows, scenarioFailureRollback, armActivationFailure, "card_zero_selectable_after_outcome"))
	fmt.Fprintf(&builder, "gate_patch_retry_reused_lease_total=%d\n",
		sumMetric(rows, scenarioFailureRollback, armGatePatchFailure, "retry_reused_existing_lease"))
	fmt.Fprintf(&builder, "cross_card_overlay_isolated_total=%d\n",
		sumMetric(rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_one_effective_unchanged"))
	fmt.Fprintf(&builder, "cross_card_wrong_evidence_rejected_total=%d\n",
		sumMetric(rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "wrong_card_evidence_rejected"))
	fmt.Fprintf(&builder, "cross_card_release_isolated_total=%d\n",
		sumMetric(rows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_one_lease_untouched_by_card_zero_release"))
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "repeat_matches=%t\n", repeatMatches)
	fmt.Fprintf(&builder, "criteria=%s\n", criteria)
	return []byte(builder.String())
}

func parentDirectory(path string) string {
	return filepath.Dir(path)
}
