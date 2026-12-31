package main

const (
	evidenceClassDeterministicModel = "deterministic_model"

	scenarioTwoCardSelection           = "two_card_selection"
	scenarioCapacityLimit              = "capacity_limit"
	scenarioSameCardOneLiveLease       = "same_card_one_live_lease"
	scenarioCardRiskDifference         = "card_risk_difference"
	scenarioFailureRollback            = "failure_rollback"
	scenarioCrossCardIsolation         = "cross_card_isolation"
	armBalancedCards                   = "balanced_cards"
	armOversizedRequest                = "oversized_request"
	armBoundaryRequest                 = "boundary_request"
	armOneLiveLeasePerCard             = "one_live_lease_per_card"
	armStaleCard                       = "stale_card"
	armMeasuredShortfallCard           = "measured_shortfall_card"
	armNoisyCard                       = "noisy_card"
	armSuccess                         = "success"
	armClaimCreateFailure              = "claim_create_failure"
	armBindFailure                     = "bind_failure"
	armActivationFailure               = "activation_failure"
	armGatePatchFailure                = "gate_patch_failure"
	armActiveLeaseOnCardZero           = "active_lease_on_card_zero"
	experimentSeed               int64 = 20261231
	trialsPerScenario                  = 5
	logicalStartMillis           int64 = 1_000_000
	logicalTickMillis            int64 = 1_000
	gateMarginMiB                int64 = 256
	telemetryMaxAgeMillis        int64 = 1_000
	nodeID                             = "node-a"
	cardZeroID                         = "node-a/card-0"
	cardOneID                          = "node-a/card-1"
	cardSliceCount                     = 2
	cardMemoryMiB                int64 = 4096
	primaryPodSliceCount               = 1
	primaryPodMemoryMiB          int64 = 3072
	smallPodMemoryMiB            int64 = 1024
	boundaryPodMemoryMiB         int64 = 3840
	oversizedPodMemoryMiB        int64 = 3841
	gpuZeroDeviceName                  = "gpu-0"
	gpuOneDeviceName                   = "gpu-1"
	claimNamespace                     = "default"
	deviceSourceLabel                  = "multicard-model"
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
		{Name: scenarioTwoCardSelection, Run: runTwoCardSelectionScenario},
		{Name: scenarioCapacityLimit, Run: runCapacityLimitScenario},
		{Name: scenarioSameCardOneLiveLease, Run: runSameCardOneLiveLeaseScenario},
		{Name: scenarioCardRiskDifference, Run: runCardRiskDifferenceScenario},
		{Name: scenarioFailureRollback, Run: runFailureRollbackScenario},
		{Name: scenarioCrossCardIsolation, Run: runCrossCardIsolationScenario},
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
		EvidenceClass: evidenceClassDeterministicModel,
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
