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
	frozenCSVSHA256     = "0cbfa665eb7ab8d79a9a015cfe690ec2ecc9f4a02871e612e7ab61f76e73e281"
	frozenSummarySHA256 = "6947d902465fb25d668190c0d9b812a0771858bff3528a5d566c2607570a5058"
	expectedRowCount    = 545
)

func TestActiveMulticardDeterminismAndPins(t *testing.T) {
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
	checkedInCSV, err := os.ReadFile(filepath.Join("active-multicard.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstCSV, checkedInCSV) {
		t.Fatal("in-process results differ from checked-in active-multicard.csv")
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
	summaryText := string(summaryData)
	for _, line := range []string{
		"runner=experiments/active-multicard\n",
		"evidence_class=deterministic_model\n",
		"claim_grade=false\n",
		"scenarios=6\n",
		"rows=545\n",
		"failures=0\n",
		"criteria=pass\n",
		"repeat_matches=true\n",
		"csv_sha256=" + frozenCSVSHA256 + "\n",
	} {
		if !strings.Contains(summaryText, line) {
			t.Fatalf("summary does not record %q", strings.TrimSpace(line))
		}
	}
	if failedCheckCount(firstRows) != 0 {
		t.Fatalf("failed check count = %d, want 0", failedCheckCount(firstRows))
	}

	assertMetricSum(t, firstRows, scenarioTwoCardSelection, armBalancedCards, "selected_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTwoCardSelection, armBalancedCards, "selected_device_gpu_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTwoCardSelection, armBalancedCards, "selected_pool_node_a", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTwoCardSelection, armBalancedCards, "selected_node_a", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTwoCardSelection, armBalancedCards, "exact_claim_device_matches_plan", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioTwoCardSelection, armBalancedCards, "live_lease_count", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioCapacityLimit, armOversizedRequest, "request_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCapacityLimit, armOversizedRequest, "rejected_card_count", int64(2*trialsPerScenario))
	assertMetricSum(t, firstRows, scenarioCapacityLimit, armOversizedRequest, "measured_shortfall_card_count", int64(2*trialsPerScenario))
	assertMetricSum(t, firstRows, scenarioCapacityLimit, armOversizedRequest, "created_lease_count", 0)
	assertMetricSum(t, firstRows, scenarioCapacityLimit, armBoundaryRequest, "request_admitted", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCapacityLimit, armBoundaryRequest, "selected_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCapacityLimit, armBoundaryRequest, "selected_device_gpu_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCapacityLimit, armBoundaryRequest, "created_lease_count", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "raw_capacity_only_would_pick_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "raw_exact_device_blocks_occupied_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "first_selected_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "second_selected_card_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "second_selected_device_gpu_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "second_avoided_occupied_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "third_rejected_all_cards_occupied", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "third_created_lease_count", 0)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "live_leases_on_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "live_leases_on_card_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioSameCardOneLiveLease, armOneLiveLeasePerCard, "total_live_leases", int64(2*trialsPerScenario))

	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armStaleCard, "stale_card_rejected_by_gate", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armStaleCard, "selected_healthy_card_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armStaleCard, "selected_healthy_device_gpu_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armStaleCard, "selected_risky_card_zero", 0)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armMeasuredShortfallCard, "shortfall_card_rejected_by_gate", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armMeasuredShortfallCard, "selected_healthy_card_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armMeasuredShortfallCard, "selected_healthy_device_gpu_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armMeasuredShortfallCard, "selected_risky_card_zero", 0)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armNoisyCard, "noisy_card_scored_below_healthy_card", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armNoisyCard, "noisy_card_gate_admitted", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armNoisyCard, "selected_quiet_card_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armNoisyCard, "selected_quiet_device_gpu_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCardRiskDifference, armNoisyCard, "selected_noisy_card_zero", 0)

	assertMetricSum(t, firstRows, scenarioFailureRollback, armSuccess, "gate_retained", 0)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armSuccess, "gate_removed_after_outcome", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armSuccess, "live_leases_after_outcome", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armSuccess, "ordered_controller_sequence", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armSuccess, "exact_claim_device_matches_lease", trialsPerScenario)
	for _, arm := range []string{armClaimCreateFailure, armBindFailure, armActivationFailure} {
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "gate_retained", trialsPerScenario)
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "gate_removed_after_outcome", 0)
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "live_leases_after_outcome", 0)
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "pending_lease_aborted", trialsPerScenario)
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "card_zero_selectable_after_outcome", trialsPerScenario)
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "duplicate_lease_created", 0)
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "ordered_controller_sequence", 0)
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "exact_claim_device_matches_lease", 0)
	}
	assertMetricSum(t, firstRows, scenarioFailureRollback, armClaimCreateFailure, "claim_deleted_with_uid_precondition", 0)
	for _, arm := range []string{armBindFailure, armActivationFailure} {
		assertMetricSum(t, firstRows, scenarioFailureRollback, arm, "claim_deleted_with_uid_precondition", trialsPerScenario)
	}
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "gate_retained", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "gate_removed_after_outcome", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "live_leases_after_outcome", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "pending_lease_aborted", 0)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "claim_deleted_with_uid_precondition", 0)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "card_zero_selectable_after_outcome", 0)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "retry_reused_existing_lease", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "ordered_controller_sequence", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioFailureRollback, armGatePatchFailure, "exact_claim_device_matches_lease", trialsPerScenario)

	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "first_selected_card_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_zero_effective_free_reduced", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_one_effective_unchanged", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "second_selected_card_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "second_selected_device_gpu_one", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_zero_lease_unchanged_after_card_one_lease", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "wrong_card_evidence_rejected", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "leases_unchanged_after_rejected_evidence", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_zero_released_with_matching_evidence", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_one_lease_untouched_by_card_zero_release", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "live_leases_after_card_zero_release", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_zero_reselectable_after_release", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "third_selected_device_gpu_zero", trialsPerScenario)
	assertMetricSum(t, firstRows, scenarioCrossCardIsolation, armActiveLeaseOnCardZero, "card_one_still_occupied_after_third_selection", trialsPerScenario)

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
		if record[3] != evidenceClassDeterministicModel {
			t.Fatalf("CSV row %d evidence_class = %q, want %q", rowIndex+1, record[3], evidenceClassDeterministicModel)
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
	csvPath := filepath.Join(directory, "nested", "active-multicard.csv")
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

func assertMetricSum(t *testing.T, rows []metricRow, scenario, arm, metric string, expected int64) {
	t.Helper()
	if got := sumMetric(rows, scenario, arm, metric); got != expected {
		t.Fatalf("%s/%s %s sum = %d, want %d", scenario, arm, metric, got, expected)
	}
}
