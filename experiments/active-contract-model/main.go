// Command active-contract-model explores bounded models of the active C1-C3
// admission contract and constructed negative controls. It is an abstract
// finite-state check over pre-registered bounds, not model checking of
// production code and not a machine-checked proof.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	modelGateAdmission    = "gate_admission"
	modelIdentityRecovery = "identity_recovery"
	modelEvidenceBinding  = "evidence_binding"
	modelClosedLoop       = "closed_loop"
)

const (
	counterGateUnsafeAdmit                  = "gate_unsafe_admit"
	counterGateStaleMeasured                = "gate_stale_measured"
	counterGateFutureMeasured               = "gate_future_measured"
	counterGateMissingMeasured              = "gate_missing_measured"
	counterGateMarginShortfall              = "gate_margin_shortfall"
	counterGateFeasibilityShortfall         = "gate_feasibility_shortfall"
	counterGateTrueShortfall                = "gate_true_shortfall"
	counterGateDisabledOverride             = "gate_disabled_override"
	counterGateScoreOverride                = "gate_score_override"
	counterGateDeclaredUnavailable          = "gate_declared_unavailable"
	counterIdentityViolation                = "identity_violation"
	counterIdentityReinterpretation         = "identity_reinterpretation"
	counterIdentityDuplicateLive            = "identity_duplicate_live_occupancy"
	counterIdentitySnapshotFreeLive         = "identity_snapshot_free_live_capacity"
	counterIdentityTerminalResurrect        = "identity_terminal_resurrection"
	counterEvidenceViolation                = "evidence_violation"
	counterEvidenceUnboundActive            = "evidence_unbound_active"
	counterEvidenceTimerActive              = "evidence_timer_reclaimed_active"
	counterEvidenceTimerBoundPending        = "evidence_timer_reclaimed_bound_pending"
	counterEvidenceMissing                  = "evidence_missing"
	counterEvidenceIncomplete               = "evidence_incomplete"
	counterEvidenceWrongIdentity            = "evidence_wrong_identity"
	counterEvidenceUnauthorized             = "evidence_unauthorized_observer"
	counterEvidenceInvalidTimestamp         = "evidence_invalid_timestamp"
	counterEvidenceDoubleReturn             = "evidence_double_capacity_return"
	counterEvidenceTerminalResurrect        = "evidence_terminal_resurrection"
	counterClosedLoopViolation              = "closed_loop_violation"
	counterClosedLoopObserverAnnotationLoss = "closed_loop_observer_annotation_loss"
	counterClosedLoopAnnotationConflict     = "closed_loop_annotation_conflict_accepted"
	counterClosedLoopEvidenceOrdering       = "closed_loop_evidence_ordering"
	counterClosedLoopEvidenceFreshness      = "closed_loop_evidence_freshness"
	counterClosedLoopStrictPathBypass       = "closed_loop_strict_path_bypass"
	counterClosedLoopPreemptBypass          = "closed_loop_preempt_bypass"
	counterClosedLoopCapacityDoubleReturn   = "closed_loop_capacity_double_return"
	counterClosedLoopCapacityEarlyReturn    = "closed_loop_capacity_early_return"
)

var mainCounterNames = []string{
	counterGateUnsafeAdmit,
	counterIdentityViolation,
	counterEvidenceViolation,
	counterClosedLoopViolation,
}

var counterNames = []string{
	counterGateUnsafeAdmit,
	counterGateStaleMeasured,
	counterGateFutureMeasured,
	counterGateMissingMeasured,
	counterGateMarginShortfall,
	counterGateFeasibilityShortfall,
	counterGateTrueShortfall,
	counterGateDisabledOverride,
	counterGateScoreOverride,
	counterGateDeclaredUnavailable,
	counterIdentityViolation,
	counterIdentityReinterpretation,
	counterIdentityDuplicateLive,
	counterIdentitySnapshotFreeLive,
	counterIdentityTerminalResurrect,
	counterEvidenceViolation,
	counterEvidenceUnboundActive,
	counterEvidenceTimerActive,
	counterEvidenceTimerBoundPending,
	counterEvidenceMissing,
	counterEvidenceIncomplete,
	counterEvidenceWrongIdentity,
	counterEvidenceUnauthorized,
	counterEvidenceInvalidTimestamp,
	counterEvidenceDoubleReturn,
	counterEvidenceTerminalResurrect,
	counterClosedLoopViolation,
	counterClosedLoopObserverAnnotationLoss,
	counterClosedLoopAnnotationConflict,
	counterClosedLoopEvidenceOrdering,
	counterClosedLoopEvidenceFreshness,
	counterClosedLoopStrictPathBypass,
	counterClosedLoopPreemptBypass,
	counterClosedLoopCapacityDoubleReturn,
	counterClosedLoopCapacityEarlyReturn,
}

const (
	statusPass              = "pass"
	statusViolationDetected = "violation_detected"
	statusContractFailed    = "contract_failed"
	statusMutantMissed      = "mutant_missed"
)

const armContract = "contract"

const (
	armGateIgnoreFreshness       = "mutant_ignore_freshness"
	armGateIgnoreMargin          = "mutant_ignore_margin"
	armGateIgnoreFeasibility     = "mutant_ignore_feasibility"
	armGateScoreOverride         = "mutant_score_override"
	armGateDisableGate           = "mutant_disable_gate"
	armGateDeclaredFallback      = "mutant_declared_fallback"
	armIdentityReinterpretation  = "mutant_identity_reinterpretation"
	armIdentityTerminalResurrect = "mutant_terminal_resurrection"
	armIdentitySnapshotFreeLive  = "mutant_snapshot_free_live_capacity"
	armIdentityDuplicateLive     = "mutant_duplicate_live_occupancy"
	armEvidenceTimerActive       = "mutant_timer_reclaim_active"
	armEvidenceTimerBoundPending = "mutant_timer_reclaim_bound_pending"
	armEvidenceUnboundActive     = "mutant_unbound_active"
	armEvidenceIncomplete        = "mutant_incomplete_evidence"
	armEvidenceWrongIdentity     = "mutant_wrong_identity_evidence"
	armEvidenceUnauthorized      = "mutant_unauthorized_observer"
	armEvidenceInvalidTimestamp  = "mutant_invalid_evidence_timestamp"
	armEvidenceDoubleReturn      = "mutant_double_capacity_return"
	armEvidenceTerminalResurrect = "mutant_evidence_terminal_resurrection"

	armClosedLoopObserverAnnotationsOnly = "mutant_observer_annotations_only"
	armClosedLoopAnnotationConflict      = "mutant_annotation_conflict_ignored"
	armClosedLoopEvidenceOrdering        = "mutant_evidence_ordering"
	armClosedLoopEvidenceFreshness       = "mutant_evidence_freshness"
	armClosedLoopStrictPathBypass        = "mutant_strict_path_bypass"
	armClosedLoopPreemptBypass           = "mutant_preempt_bypass"
	armClosedLoopCapacityDoubleReturn    = "mutant_double_capacity_return"
	armClosedLoopCapacityEarlyReturn     = "mutant_capacity_early_return"
)

// ArmSpec fixes one CSV row's model and arm. ExpectedCounters is empty for the
// contract arm and names the detail counters that must all be positive for a
// constructed mutant.
type ArmSpec struct {
	Model            string
	Arm              string
	ExpectedCounters []string
}

func contractSpec(model string) ArmSpec {
	return ArmSpec{Model: model, Arm: armContract}
}

func mutantSpec(model, arm string, expected ...string) ArmSpec {
	return ArmSpec{Model: model, Arm: arm, ExpectedCounters: expected}
}

var armSpecs = []ArmSpec{
	contractSpec(modelGateAdmission),
	mutantSpec(modelGateAdmission, armGateIgnoreFreshness, counterGateStaleMeasured, counterGateFutureMeasured, counterGateMissingMeasured, counterGateTrueShortfall),
	mutantSpec(modelGateAdmission, armGateIgnoreMargin, counterGateMarginShortfall, counterGateTrueShortfall),
	mutantSpec(modelGateAdmission, armGateIgnoreFeasibility, counterGateFeasibilityShortfall, counterGateDeclaredUnavailable),
	mutantSpec(modelGateAdmission, armGateScoreOverride, counterGateScoreOverride, counterGateStaleMeasured, counterGateFutureMeasured, counterGateMissingMeasured, counterGateMarginShortfall, counterGateFeasibilityShortfall, counterGateDeclaredUnavailable, counterGateTrueShortfall),
	mutantSpec(modelGateAdmission, armGateDisableGate, counterGateDisabledOverride, counterGateStaleMeasured, counterGateFutureMeasured, counterGateMissingMeasured, counterGateMarginShortfall, counterGateTrueShortfall),
	mutantSpec(modelGateAdmission, armGateDeclaredFallback, counterGateDeclaredUnavailable),
	contractSpec(modelIdentityRecovery),
	mutantSpec(modelIdentityRecovery, armIdentityReinterpretation, counterIdentityReinterpretation),
	mutantSpec(modelIdentityRecovery, armIdentityTerminalResurrect, counterIdentityTerminalResurrect),
	mutantSpec(modelIdentityRecovery, armIdentitySnapshotFreeLive, counterIdentitySnapshotFreeLive),
	mutantSpec(modelIdentityRecovery, armIdentityDuplicateLive, counterIdentityDuplicateLive),
	contractSpec(modelEvidenceBinding),
	mutantSpec(modelEvidenceBinding, armEvidenceTimerActive, counterEvidenceTimerActive),
	mutantSpec(modelEvidenceBinding, armEvidenceTimerBoundPending, counterEvidenceTimerBoundPending),
	mutantSpec(modelEvidenceBinding, armEvidenceUnboundActive, counterEvidenceUnboundActive),
	mutantSpec(modelEvidenceBinding, armEvidenceIncomplete, counterEvidenceMissing, counterEvidenceIncomplete),
	mutantSpec(modelEvidenceBinding, armEvidenceWrongIdentity, counterEvidenceWrongIdentity),
	mutantSpec(modelEvidenceBinding, armEvidenceUnauthorized, counterEvidenceUnauthorized),
	mutantSpec(modelEvidenceBinding, armEvidenceInvalidTimestamp, counterEvidenceInvalidTimestamp),
	mutantSpec(modelEvidenceBinding, armEvidenceDoubleReturn, counterEvidenceDoubleReturn),
	mutantSpec(modelEvidenceBinding, armEvidenceTerminalResurrect, counterEvidenceTerminalResurrect),
	contractSpec(modelClosedLoop),
	mutantSpec(modelClosedLoop, armClosedLoopObserverAnnotationsOnly, counterClosedLoopObserverAnnotationLoss),
	mutantSpec(modelClosedLoop, armClosedLoopAnnotationConflict, counterClosedLoopAnnotationConflict),
	mutantSpec(modelClosedLoop, armClosedLoopEvidenceOrdering, counterClosedLoopEvidenceOrdering),
	mutantSpec(modelClosedLoop, armClosedLoopEvidenceFreshness, counterClosedLoopEvidenceFreshness),
	mutantSpec(modelClosedLoop, armClosedLoopStrictPathBypass, counterClosedLoopStrictPathBypass),
	mutantSpec(modelClosedLoop, armClosedLoopPreemptBypass, counterClosedLoopPreemptBypass),
	mutantSpec(modelClosedLoop, armClosedLoopCapacityDoubleReturn, counterClosedLoopCapacityDoubleReturn),
	mutantSpec(modelClosedLoop, armClosedLoopCapacityEarlyReturn, counterClosedLoopCapacityEarlyReturn),
}

// Result is one explored model/arm row. Detail counters diagnose subsets of
// the three main counters and are not added again to TotalViolations.
type Result struct {
	Model           string
	Arm             string
	ReachableStates int
	Transitions     int
	MaxDepth        int
	Counters        map[string]int
	TotalViolations int
	Verdict         string
}

type violationDelta map[string]int

func newResult(model, arm string) Result {
	counters := make(map[string]int, len(counterNames))
	for _, name := range counterNames {
		counters[name] = 0
	}
	return Result{Model: model, Arm: arm, Counters: counters}
}

func (result *Result) addDelta(delta violationDelta) {
	for name, value := range delta {
		if value == 0 {
			continue
		}
		result.Counters[name] += value
	}
}

func totalViolations(result Result) int {
	total := 0
	for _, name := range mainCounterNames {
		total += result.Counters[name]
	}
	return total
}

func modelMainCounter(model string) (string, bool) {
	switch model {
	case modelGateAdmission:
		return counterGateUnsafeAdmit, true
	case modelIdentityRecovery:
		return counterIdentityViolation, true
	case modelEvidenceBinding:
		return counterEvidenceViolation, true
	case modelClosedLoop:
		return counterClosedLoopViolation, true
	default:
		return "", false
	}
}

func knownCounter(name string) bool {
	for _, known := range counterNames {
		if known == name {
			return true
		}
	}
	return false
}

func main() {
	outputDirectory := flag.String("output", filepath.Join("experiments", "active-contract-model", "data"),
		"output directory for CSV, repeat CSV, summary, and metadata sidecars")
	flag.Parse()
	if flag.NArg() != 0 {
		fail(fmt.Errorf("unexpected arguments: %v", flag.Args()))
	}

	first, err := runAll()
	if err != nil {
		fail(err)
	}
	if err := validateCriteria(first, defaultSearchLimits); err != nil {
		fail(err)
	}
	second, err := runAll()
	if err != nil {
		fail(err)
	}
	if err := validateCriteria(second, defaultSearchLimits); err != nil {
		fail(err)
	}
	csvData, err := renderResults(first)
	if err != nil {
		fail(err)
	}
	repeatData, err := renderResults(second)
	if err != nil {
		fail(err)
	}
	if string(csvData) != string(repeatData) {
		fail(fmt.Errorf("repeat run produced different CSV bytes"))
	}
	summaryData := renderSummary(first, csvData)
	command := fmt.Sprintf("go run ./experiments/active-contract-model --output %s", *outputDirectory)
	if err := writeArtifacts(*outputDirectory, csvData, repeatData, summaryData, command, time.Now()); err != nil {
		fail(err)
	}
	sum := sha256.Sum256(csvData)
	fmt.Printf("wrote %d rows to %s (criteria: pass, sha256: %s)\n", len(first), *outputDirectory, hex.EncodeToString(sum[:]))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "active-contract-model:", err)
	os.Exit(1)
}

func validateArmSpecs() error {
	if len(armSpecs) == 0 {
		return fmt.Errorf("no arm specs registered")
	}
	seen := make(map[string]struct{}, len(armSpecs))
	for _, spec := range armSpecs {
		key := spec.Model + "/" + spec.Arm
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("duplicate arm spec %s", key)
		}
		seen[key] = struct{}{}
		if _, ok := modelMainCounter(spec.Model); !ok {
			return fmt.Errorf("model %q has no main counter", spec.Model)
		}
		if spec.Arm == armContract {
			if len(spec.ExpectedCounters) != 0 {
				return fmt.Errorf("contract arm %s must not have expected counters", key)
			}
			continue
		}
		if len(spec.ExpectedCounters) == 0 {
			return fmt.Errorf("mutant arm %s has no expected counter", key)
		}
		for _, counter := range spec.ExpectedCounters {
			if !knownCounter(counter) {
				return fmt.Errorf("%s expects unknown counter %q", key, counter)
			}
			for _, mainName := range mainCounterNames {
				if counter == mainName {
					return fmt.Errorf("%s expects main counter %q; name a detail counter", key, counter)
				}
			}
		}
	}
	return nil
}

func runAll() ([]Result, error) {
	return runAllWithLimits(defaultSearchLimits)
}

func runAllWithLimits(limits searchLimits) ([]Result, error) {
	if err := validateArmSpecs(); err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(armSpecs))
	for _, spec := range armSpecs {
		result, err := runArm(spec, limits)
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", spec.Model, spec.Arm, err)
		}
		result.TotalViolations = totalViolations(result)
		result.Verdict = verdictFor(spec, result)
		results = append(results, result)
	}
	return results, nil
}

func runArm(spec ArmSpec, limits searchLimits) (Result, error) {
	result := newResult(spec.Model, spec.Arm)
	var err error
	switch spec.Model {
	case modelGateAdmission:
		err = runGateArm(spec.Arm, limits, &result)
	case modelIdentityRecovery:
		err = runIdentityArm(spec.Arm, limits, &result)
	case modelEvidenceBinding:
		err = runEvidenceArm(spec.Arm, limits, &result)
	case modelClosedLoop:
		err = runClosedLoopArm(spec.Arm, limits, &result)
	default:
		return Result{}, fmt.Errorf("unknown model %q", spec.Model)
	}
	if err != nil {
		return Result{}, err
	}
	result.TotalViolations = totalViolations(result)
	return result, nil
}

func verdictFor(spec ArmSpec, result Result) string {
	if spec.Arm == armContract {
		if result.TotalViolations == 0 {
			return statusPass
		}
		return statusContractFailed
	}
	if result.TotalViolations <= 0 {
		return statusMutantMissed
	}
	for _, counter := range spec.ExpectedCounters {
		if result.Counters[counter] <= 0 {
			return statusMutantMissed
		}
	}
	return statusViolationDetected
}

func validateCriteria(results []Result, limits searchLimits) error {
	if err := validateArmSpecs(); err != nil {
		return err
	}
	if len(results) != len(armSpecs) {
		return fmt.Errorf("got %d results, want %d", len(results), len(armSpecs))
	}
	for index, spec := range armSpecs {
		result := results[index]
		if result.Model != spec.Model || result.Arm != spec.Arm {
			return fmt.Errorf("row %d is %s/%s, want %s/%s", index, result.Model, result.Arm, spec.Model, spec.Arm)
		}
		if result.ReachableStates <= 0 || result.Transitions <= 0 || result.MaxDepth < 0 {
			return fmt.Errorf("%s/%s has invalid exploration counts: states=%d transitions=%d depth=%d",
				spec.Model, spec.Arm, result.ReachableStates, result.Transitions, result.MaxDepth)
		}
		if result.ReachableStates > limits.MaximumStates ||
			result.Transitions > limits.MaximumTransitions ||
			result.MaxDepth > limits.MaximumSearchDepth {
			return fmt.Errorf("%s/%s exceeds a guard: states=%d transitions=%d depth=%d",
				spec.Model, spec.Arm, result.ReachableStates, result.Transitions, result.MaxDepth)
		}
		if len(result.Counters) != len(counterNames) {
			return fmt.Errorf("%s/%s has %d counters, want %d", spec.Model, spec.Arm, len(result.Counters), len(counterNames))
		}
		for _, name := range counterNames {
			value, ok := result.Counters[name]
			if !ok {
				return fmt.Errorf("%s/%s missing counter %s", spec.Model, spec.Arm, name)
			}
			if value < 0 {
				return fmt.Errorf("%s/%s counter %s is negative: %d", spec.Model, spec.Arm, name, value)
			}
		}
		sum := totalViolations(result)
		if result.TotalViolations != sum {
			return fmt.Errorf("%s/%s total %d does not equal main counter sum %d",
				spec.Model, spec.Arm, result.TotalViolations, sum)
		}
		mainName, _ := modelMainCounter(spec.Model)
		if spec.Arm == armContract {
			if result.TotalViolations != 0 {
				return fmt.Errorf("%s/%s has %d contract violations", spec.Model, spec.Arm, result.TotalViolations)
			}
			for _, name := range counterNames {
				if result.Counters[name] != 0 {
					return fmt.Errorf("%s/%s contract counter %s is %d", spec.Model, spec.Arm, name, result.Counters[name])
				}
			}
			if result.Verdict != statusPass {
				return fmt.Errorf("%s/%s contract verdict %q, want %q", spec.Model, spec.Arm, result.Verdict, statusPass)
			}
			continue
		}
		if result.Counters[mainName] <= 0 {
			return fmt.Errorf("%s/%s expected main counter %s > 0, got %d",
				spec.Model, spec.Arm, mainName, result.Counters[mainName])
		}
		allowedDetails := make(map[string]bool, len(spec.ExpectedCounters))
		for _, counter := range spec.ExpectedCounters {
			allowedDetails[counter] = true
			if result.Counters[counter] <= 0 {
				return fmt.Errorf("%s/%s expected %s > 0, got %d",
					spec.Model, spec.Arm, counter, result.Counters[counter])
			}
		}
		for _, counter := range counterNames {
			if counter == mainName || allowedDetails[counter] {
				continue
			}
			if result.Counters[counter] != 0 {
				return fmt.Errorf("%s/%s has unexpected nonzero counter %s = %d",
					spec.Model, spec.Arm, counter, result.Counters[counter])
			}
		}
		if result.TotalViolations <= 0 || result.Verdict != statusViolationDetected {
			return fmt.Errorf("%s/%s mutant not detected: total=%d verdict=%q",
				spec.Model, spec.Arm, result.TotalViolations, result.Verdict)
		}
	}
	return nil
}
