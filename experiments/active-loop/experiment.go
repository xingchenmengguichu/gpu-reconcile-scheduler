package main

import (
	"math/rand"
)

const (
	evidenceClassSyntheticFunctional = "synthetic_functional"

	scenarioPodDelete          = "pod_delete_without_device_release"
	scenarioConcurrentAdmit    = "concurrent_capacity_admit"
	scenarioConcurrentReserve  = "concurrent_capacity_reserve"
	scenarioEvidenceValidation = "evidence_validation"
	scenarioTelemetryFreshness = "telemetry_freshness"
	scenarioJournalRestart     = "journal_restart"
	scenarioAdmissionOutage    = "admission_outage_fail_closed"
	scenarioLeaseFeedOutage    = "lease_feed_outage_fail_closed"
	scenarioLeaseOverlay       = "lease_overlay_self_exclusion"
	scenarioLeaseagentEvidence = "leaseagent_terminal_evidence"

	armTimerOnly     = "timer_only"
	armEvidenceGated = "evidence_gated"
)

type metricRow struct {
	Scenario      string
	Arm           string
	Trial         int
	EvidenceClass string
	Metric        string
	Observed      int64
	Expected      int64
	Pass          bool
}

type scenarioRunner struct {
	Name string
	Run  func() ([]metricRow, error)
}

func scenarioRunners() []scenarioRunner {
	return []scenarioRunner{
		{Name: scenarioPodDelete, Run: runPodDeleteScenario},
		{Name: scenarioConcurrentAdmit, Run: func() ([]metricRow, error) { return runConcurrentCapacityScenario(true) }},
		{Name: scenarioConcurrentReserve, Run: func() ([]metricRow, error) { return runConcurrentCapacityScenario(false) }},
		{Name: scenarioEvidenceValidation, Run: runEvidenceValidationScenario},
		{Name: scenarioTelemetryFreshness, Run: runTelemetryFreshnessScenario},
		{Name: scenarioJournalRestart, Run: runJournalRestartScenario},
		{Name: scenarioAdmissionOutage, Run: runAdmissionOutageScenario},
		{Name: scenarioLeaseFeedOutage, Run: runLeaseFeedOutageScenario},
		{Name: scenarioLeaseOverlay, Run: runLeaseOverlayScenario},
		{Name: scenarioLeaseagentEvidence, Run: runLeaseagentEvidenceScenario},
	}
}

func runExperiment() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for _, runner := range scenarioRunners() {
		scenarioRows, err := runner.Run()
		if err != nil {
			return nil, err
		}
		rows = append(rows, scenarioRows...)
	}
	return rows, nil
}

func addMetric(rows *[]metricRow, scenario, arm string, trial int, metric string, observed, expected int64) {
	*rows = append(*rows, metricRow{
		Scenario:      scenario,
		Arm:           arm,
		Trial:         trial,
		EvidenceClass: evidenceClassSyntheticFunctional,
		Metric:        metric,
		Observed:      observed,
		Expected:      expected,
		Pass:          observed == expected,
	})
}

func booleanValue(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func deterministicPermutation(trial, count int) []int {
	generator := rand.New(rand.NewSource(experimentSeed + int64(trial)))
	return generator.Perm(count)
}

func failedCheckCount(rows []metricRow) int {
	failed := 0
	for _, row := range rows {
		if !row.Pass {
			failed++
		}
	}
	return failed
}

func sumMetric(rows []metricRow, scenario, arm, metric string) int64 {
	var total int64
	for _, row := range rows {
		if row.Scenario == scenario && row.Arm == arm && row.Metric == metric {
			total += row.Observed
		}
	}
	return total
}
