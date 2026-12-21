// Command contract-model-v2 explores bounded refinement models of selected
// reconciliation-contract rules and constructed negative controls. It is an
// abstract finite-state check, not an execution or model check of production
// code.
package main

import (
	"bytes"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

const (
	maximumStates      = 200000
	maximumTransitions = 4000000
	maximumSearchDepth = 48
)

const (
	statusPass              = "pass"
	statusViolationDetected = "violation_detected"
	statusContractFailed    = "contract_failed"
	statusMutantMissed      = "mutant_missed"
)

const (
	modelSafetyGate     = "safety_gate"
	modelSafetyWindow   = "safety_window"
	modelSafetyEvidence = "safety_evidence"
	modelSafetyRecovery = "safety_recovery"
	modelSafetyDevice   = "safety_device"
	modelProgressQueue  = "progress_queue"
)

const (
	armContract                   = "contract"
	armIgnoreAge                  = "mutant_ignore_age"
	armIgnoreDeclaredAge          = "mutant_ignore_declared_age"
	armIgnoreHold                 = "mutant_ignore_hold"
	armFreeAtPlannedEnd           = "mutant_free_at_planned_end"
	armIgnoreHardEndEvidence      = "mutant_ignore_hard_end_evidence"
	armReleaseWithoutUnprepare    = "mutant_release_without_unprepare"
	armResurrectTerminalOnRestore = "mutant_resurrect_terminal_on_restore"
	armIgnoreReplayIdentity       = "mutant_ignore_replay_identity"
	armIgnoreDeviceConflict       = "mutant_ignore_device_conflict"
	armIgnoreOwnership            = "mutant_ignore_ownership"
	armAdoptStaleGeneration       = "mutant_adopt_stale_generation"
	armNoTimeout                  = "mutant_no_timeout"
	armIgnoreTerminalLivePod      = "mutant_ignore_terminal_live_pod"
)

// ArmSpec fixes one CSV row's model and arm. ExpectedCounter is empty for the
// contract arm and names the primary counter that must be positive for a
// constructed mutant.
type ArmSpec struct {
	Model           string
	Arm             string
	ExpectedCounter string
}

var armSpecs = []ArmSpec{
	{Model: modelSafetyGate, Arm: armContract},
	{Model: modelSafetyGate, Arm: armIgnoreAge, ExpectedCounter: "c1_unsafe_admit"},
	{Model: modelSafetyGate, Arm: armIgnoreDeclaredAge, ExpectedCounter: "c1_unsafe_admit"},
	{Model: modelSafetyWindow, Arm: armContract},
	{Model: modelSafetyWindow, Arm: armIgnoreHold, ExpectedCounter: "c5_window_violation"},
	{Model: modelSafetyWindow, Arm: armFreeAtPlannedEnd, ExpectedCounter: "c5_window_violation"},
	{Model: modelSafetyWindow, Arm: armIgnoreHardEndEvidence, ExpectedCounter: "c5_window_violation"},
	{Model: modelSafetyEvidence, Arm: armContract},
	{Model: modelSafetyEvidence, Arm: armReleaseWithoutUnprepare, ExpectedCounter: "c3_premature_release"},
	{Model: modelSafetyRecovery, Arm: armContract},
	{Model: modelSafetyRecovery, Arm: armResurrectTerminalOnRestore, ExpectedCounter: "c2_non_reinterpretation"},
	{Model: modelSafetyRecovery, Arm: armIgnoreReplayIdentity, ExpectedCounter: "c2_non_reinterpretation"},
	{Model: modelSafetyDevice, Arm: armContract},
	{Model: modelSafetyDevice, Arm: armIgnoreDeviceConflict, ExpectedCounter: "c2_non_reinterpretation"},
	{Model: modelSafetyDevice, Arm: armIgnoreOwnership, ExpectedCounter: "c2_non_reinterpretation"},
	{Model: modelSafetyDevice, Arm: armAdoptStaleGeneration, ExpectedCounter: "c2_non_reinterpretation"},
	{Model: modelProgressQueue, Arm: armContract},
	{Model: modelProgressQueue, Arm: armNoTimeout, ExpectedCounter: "progress_deadlock"},
	{Model: modelProgressQueue, Arm: armIgnoreTerminalLivePod, ExpectedCounter: "progress_fail_closed"},
}

// Result is one explored model/arm row. Detail counters are diagnostics for
// the main counters and are not added again to TotalViolations.
type Result struct {
	Model                       string
	Arm                         string
	ReachableStates             int
	Transitions                 int
	MaxDepth                    int
	C1UnsafeAdmit               int
	C1TrueShortfall             int
	C1StaleMeasured             int
	C1StaleDeclared             int
	C1MeasuredShortfall         int
	C2NonReinterpretation       int
	C2TerminalResurrection      int
	C2AuthorityOverlap          int
	C2StaleGeneration           int
	C2IdentityReinterpretation  int
	C3PrematureRelease          int
	C5WindowViolation           int
	ProgressDeadlock            int
	ProgressFailClosedViolation int
	TotalViolations             int
	Verdict                     string
}

type violationDelta struct {
	c1UnsafeAdmit              int
	c1TrueShortfall            int
	c1StaleMeasured            int
	c1StaleDeclared            int
	c1MeasuredShortfall        int
	c2NonReinterpretation      int
	c2TerminalResurrection     int
	c2AuthorityOverlap         int
	c2StaleGeneration          int
	c2IdentityReinterpretation int
	c3PrematureRelease         int
	c5WindowViolation          int
	progressDeadlock           int
	progressFailClosed         int
}

func (result *Result) addDelta(delta violationDelta) {
	result.C1UnsafeAdmit += delta.c1UnsafeAdmit
	result.C1TrueShortfall += delta.c1TrueShortfall
	result.C1StaleMeasured += delta.c1StaleMeasured
	result.C1StaleDeclared += delta.c1StaleDeclared
	result.C1MeasuredShortfall += delta.c1MeasuredShortfall
	result.C2NonReinterpretation += delta.c2NonReinterpretation
	result.C2TerminalResurrection += delta.c2TerminalResurrection
	result.C2AuthorityOverlap += delta.c2AuthorityOverlap
	result.C2StaleGeneration += delta.c2StaleGeneration
	result.C2IdentityReinterpretation += delta.c2IdentityReinterpretation
	result.C3PrematureRelease += delta.c3PrematureRelease
	result.C5WindowViolation += delta.c5WindowViolation
	result.ProgressDeadlock += delta.progressDeadlock
	result.ProgressFailClosedViolation += delta.progressFailClosed
}

func totalViolations(result Result) int {
	return result.C1UnsafeAdmit + result.C2NonReinterpretation +
		result.C3PrematureRelease + result.C5WindowViolation +
		result.ProgressDeadlock + result.ProgressFailClosedViolation
}

var resultHeader = []string{
	"model", "arm", "reachable_states", "transitions", "max_depth",
	"c1_unsafe_admit", "c1_true_shortfall", "c1_stale_measured", "c1_stale_declared",
	"c1_measured_shortfall", "c2_non_reinterpretation", "c2_terminal_resurrection",
	"c2_authority_overlap", "c2_stale_generation", "c2_identity_reinterpretation",
	"c3_premature_release", "c5_window_violation", "progress_deadlock",
	"progress_fail_closed", "total_violations", "verdict",
}

func main() {
	outPath := flag.String("out", filepath.Join("experiments", "contract-model-v2", "data", "contract-model-v2.csv"), "CSV output path")
	flag.Parse()

	results, err := runAll()
	if err != nil {
		fail(err)
	}
	if err := writeResults(*outPath, results); err != nil {
		fail(err)
	}
	if err := validateCriteria(results); err != nil {
		fail(err)
	}
	fmt.Printf("wrote %d rows to %s\n", len(results), *outPath)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "contract-model-v2:", err)
	os.Exit(1)
}

func runAll() ([]Result, error) {
	results := make([]Result, 0, len(armSpecs))
	for _, spec := range armSpecs {
		result, err := runArm(spec)
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", spec.Model, spec.Arm, err)
		}
		result.Verdict = verdictFor(spec, result)
		results = append(results, result)
	}
	return results, nil
}

func runArm(spec ArmSpec) (Result, error) {
	result := Result{Model: spec.Model, Arm: spec.Arm}
	var err error
	switch spec.Model {
	case modelSafetyGate:
		err = runGateArm(spec.Arm, &result)
	case modelSafetyWindow:
		err = runWindowArm(spec.Arm, &result)
	case modelSafetyEvidence:
		err = runEvidenceArm(spec.Arm, &result)
	case modelSafetyRecovery:
		err = runRecoveryArm(spec.Arm, &result)
	case modelSafetyDevice:
		err = runDeviceArm(spec.Arm, &result)
	case modelProgressQueue:
		err = runProgressArm(spec.Arm, &result)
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
	if counterValue(result, spec.ExpectedCounter) > 0 {
		return statusViolationDetected
	}
	return statusMutantMissed
}

func counterValue(result Result, name string) int {
	switch name {
	case "c1_unsafe_admit":
		return result.C1UnsafeAdmit
	case "c2_non_reinterpretation":
		return result.C2NonReinterpretation
	case "c3_premature_release":
		return result.C3PrematureRelease
	case "c5_window_violation":
		return result.C5WindowViolation
	case "progress_deadlock":
		return result.ProgressDeadlock
	case "progress_fail_closed":
		return result.ProgressFailClosedViolation
	default:
		return -1
	}
}

func validateCriteria(results []Result) error {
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
		if result.ReachableStates > maximumStates || result.Transitions > maximumTransitions || result.MaxDepth > maximumSearchDepth {
			return fmt.Errorf("%s/%s exceeds a guard: states=%d transitions=%d depth=%d",
				spec.Model, spec.Arm, result.ReachableStates, result.Transitions, result.MaxDepth)
		}
		if result.TotalViolations != totalViolations(result) {
			return fmt.Errorf("%s/%s total %d does not equal main counter sum %d",
				spec.Model, spec.Arm, result.TotalViolations, totalViolations(result))
		}
		if spec.Arm == armContract {
			if result.TotalViolations != 0 {
				return fmt.Errorf("%s/%s has %d contract violations", spec.Model, spec.Arm, result.TotalViolations)
			}
			continue
		}
		value := counterValue(result, spec.ExpectedCounter)
		if value <= 0 {
			return fmt.Errorf("%s/%s expected %s > 0, got %d", spec.Model, spec.Arm, spec.ExpectedCounter, value)
		}
	}
	return nil
}

type explorationNode[S comparable] struct {
	state S
	depth int
}

// explore performs deterministic breadth-first exploration with fail-closed
// state, transition, and depth guards. afterExpand receives the number of
// applied outgoing transitions for each visited state.
func explore[S comparable, A any](
	start S,
	enumerate func(S) []A,
	apply func(S, A) (S, bool, violationDelta),
	afterExpand func(S, int),
	result *Result,
) error {
	queue := []explorationNode[S]{{state: start}}
	visited := map[S]struct{}{start: {}}

	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if current.depth > result.MaxDepth {
			result.MaxDepth = current.depth
		}
		appliedCount := 0
		for _, action := range enumerate(current.state) {
			next, applied, delta := apply(current.state, action)
			if !applied {
				continue
			}
			appliedCount++
			result.Transitions++
			if result.Transitions > maximumTransitions {
				return fmt.Errorf("transition cap %d exceeded", maximumTransitions)
			}
			result.addDelta(delta)
			if _, seen := visited[next]; seen {
				continue
			}
			if len(visited) >= maximumStates {
				return fmt.Errorf("state cap %d exceeded", maximumStates)
			}
			nextDepth := current.depth + 1
			if nextDepth > maximumSearchDepth {
				return fmt.Errorf("search depth cap %d exceeded", maximumSearchDepth)
			}
			visited[next] = struct{}{}
			queue = append(queue, explorationNode[S]{state: next, depth: nextDepth})
		}
		if afterExpand != nil {
			afterExpand(current.state, appliedCount)
		}
	}
	result.ReachableStates = len(visited)
	return nil
}

func renderResults(results []Result) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(resultHeader); err != nil {
		return nil, err
	}
	for _, result := range results {
		row := []string{
			result.Model,
			result.Arm,
			strconv.Itoa(result.ReachableStates),
			strconv.Itoa(result.Transitions),
			strconv.Itoa(result.MaxDepth),
			strconv.Itoa(result.C1UnsafeAdmit),
			strconv.Itoa(result.C1TrueShortfall),
			strconv.Itoa(result.C1StaleMeasured),
			strconv.Itoa(result.C1StaleDeclared),
			strconv.Itoa(result.C1MeasuredShortfall),
			strconv.Itoa(result.C2NonReinterpretation),
			strconv.Itoa(result.C2TerminalResurrection),
			strconv.Itoa(result.C2AuthorityOverlap),
			strconv.Itoa(result.C2StaleGeneration),
			strconv.Itoa(result.C2IdentityReinterpretation),
			strconv.Itoa(result.C3PrematureRelease),
			strconv.Itoa(result.C5WindowViolation),
			strconv.Itoa(result.ProgressDeadlock),
			strconv.Itoa(result.ProgressFailClosedViolation),
			strconv.Itoa(result.TotalViolations),
			result.Verdict,
		}
		if err := writer.Write(row); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeResults(path string, results []Result) error {
	data, err := renderResults(results)
	if err != nil {
		return err
	}
	if directory := filepath.Dir(path); directory != "." {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
