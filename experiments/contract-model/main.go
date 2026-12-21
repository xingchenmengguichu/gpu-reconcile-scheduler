// Command contract-model explores a bounded abstract transition system for the
// reconciliation contract and three constructed negative controls. It is a
// model, not an execution of production code.
package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

const (
	cardCount          = 2
	podCount           = 2
	cardSlices         = 2
	cardMemoryMiB      = 2048
	requestSlices      = 1
	requestMemoryMiB   = 1536
	gateMarginMiB      = 128
	minimumClockTick   = 1
	maximumClockTick   = 2
	scheduledTicks     = 1
	maximumStates      = 200000
	maximumTransitions = 4000000
	maximumSearchDepth = 32
)

const (
	statusPass              = "pass"
	statusViolationDetected = "violation_detected"
	statusContractFailed    = "contract_failed"
	statusMutantMissed      = "mutant_missed"
)

// Arm names one model variant. The contract arm enforces the full abstract
// contract; each mutant disables one rule and acts as a negative control.
type Arm string

const (
	armContract                Arm = "contract"
	armIgnoreGate              Arm = "mutant_ignore_gate"
	armIgnoreCommitments       Arm = "mutant_ignore_commitments"
	armReleaseWithoutUnprepare Arm = "mutant_release_without_unprepare"
)

var arms = []Arm{armContract, armIgnoreGate, armIgnoreCommitments, armReleaseWithoutUnprepare}

// SnapshotState is the decision-time telemetry classification for one card.
// Freshness and measured free memory are abstracted together; absolute sample
// timestamps are not modelled.
type SnapshotState uint8

const (
	snapshotFreshFull SnapshotState = iota
	snapshotFreshShort
	snapshotStaleFlag
	snapshotStaleAge
	snapshotFutureSample
	snapshotDeclaredStale
	snapshotStateCount
)

// PodPhase is the abstract lease and eviction-evidence state for one request.
type PodPhase uint8

const (
	phaseNone PodPhase = iota
	phasePending
	phaseActive
	phaseActivePodGone
	phaseActiveDeviceReleased
	phaseActiveEvidenced
	phaseReleased
	phaseExpired
	phaseFailed
)

// PodState carries the card and reservation tick while the lease is live. A
// terminal or absent lease stores -1 and 0 because it no longer occupies
// capacity and cannot transition again.
type PodState struct {
	Phase           PodPhase
	Card            int8
	ReservationTick int8
}

// State is a complete abstract system state. It is comparable and therefore
// usable directly as a visited-set key.
type State struct {
	NowTick int8
	Cards   [cardCount]SnapshotState
	Pods    [podCount]PodState
}

// ActionKind enumerates model transitions.
type ActionKind uint8

const (
	actionSnapshotUpdate ActionKind = iota
	actionAdvanceTick
	actionAdmit
	actionActivate
	actionObservePodGone
	actionObserveDeviceReleased
	actionCompleteReleased
	actionCompleteExpired
	actionCompleteFailed
	actionReclaimDue
)

// Action is one deterministic model event.
type Action struct {
	Kind     ActionKind
	Pod      int
	Card     int
	Snapshot SnapshotState
}

// ArmResult records one arm's exhaustive exploration summary.
type ArmResult struct {
	Arm                    Arm
	ReachableStates        int
	Transitions            int
	MaximumDepth           int
	UnsafeAdmit            int
	DuplicateOrResurrected int
	PrematureRelease       int
	WindowViolation        int
	TotalViolations        int
	Verdict                string
}

var resultHeader = []string{
	"arm", "reachable_states", "transitions", "max_depth",
	"c1_unsafe_admit", "c2_duplicate_or_resurrected_capacity",
	"c3_premature_release", "c5_window_violation", "violations_total",
	"verdict",
}

func main() {
	outPath := flag.String("out", filepath.Join("experiments", "contract-model", "data", "contract-model.csv"), "CSV output path")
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
	fmt.Fprintln(os.Stderr, "contract-model:", err)
	os.Exit(1)
}

func emptyPodState() PodState {
	return PodState{Phase: phaseNone, Card: -1}
}

func initialStates() [cardCount]SnapshotState {
	var cards [cardCount]SnapshotState
	for index := range cards {
		cards[index] = snapshotFreshFull
	}
	return cards
}

func initialState() State {
	var pods [podCount]PodState
	for index := range pods {
		pods[index] = emptyPodState()
	}
	return State{NowTick: minimumClockTick, Cards: initialStates(), Pods: pods}
}

func runAll() ([]ArmResult, error) {
	results := make([]ArmResult, 0, len(arms))
	for _, arm := range arms {
		result, err := explore(arm)
		if err != nil {
			return nil, fmt.Errorf("arm %s: %w", arm, err)
		}
		result.Verdict = verdictFor(arm, result.TotalViolations)
		results = append(results, result)
	}
	return results, nil
}

func verdictFor(arm Arm, totalViolations int) string {
	if arm == armContract {
		if totalViolations == 0 {
			return statusPass
		}
		return statusContractFailed
	}
	if totalViolations > 0 {
		return statusViolationDetected
	}
	return statusMutantMissed
}

func validateCriteria(results []ArmResult) error {
	if len(results) != len(arms) {
		return fmt.Errorf("got %d arm results, want %d", len(results), len(arms))
	}
	for _, result := range results {
		switch result.Arm {
		case armContract:
			if result.TotalViolations != 0 {
				return fmt.Errorf("contract arm has %d invariant violations; want 0", result.TotalViolations)
			}
		case armIgnoreGate:
			if result.UnsafeAdmit == 0 {
				return errors.New("mutant_ignore_gate did not trigger unsafe_admit")
			}
		case armIgnoreCommitments:
			if result.DuplicateOrResurrected == 0 {
				return errors.New("mutant_ignore_commitments did not trigger duplicate_or_resurrected_capacity")
			}
		case armReleaseWithoutUnprepare:
			if result.PrematureRelease == 0 {
				return errors.New("mutant_release_without_unprepare did not trigger premature_release")
			}
		default:
			return fmt.Errorf("unknown arm %s", result.Arm)
		}
	}
	return nil
}

type queueNode struct {
	state State
	depth int
}

func explore(arm Arm) (ArmResult, error) {
	result := ArmResult{Arm: arm}
	start := initialState()
	queue := []queueNode{{state: start, depth: 0}}
	visited := map[State]struct{}{start: {}}

	for head := 0; head < len(queue); head++ {
		node := queue[head]
		if node.depth > result.MaximumDepth {
			result.MaximumDepth = node.depth
		}
		actions := enumerateActions(node.state)
		for _, action := range actions {
			next, applied := applyAction(arm, node.state, action)
			if !applied {
				continue
			}
			result.Transitions++
			if result.Transitions > maximumTransitions {
				return ArmResult{}, fmt.Errorf("transition cap %d exceeded", maximumTransitions)
			}
			recordViolations(&result, action, node.state, next)
			if _, seen := visited[next]; seen {
				continue
			}
			if len(visited) >= maximumStates {
				return ArmResult{}, fmt.Errorf("state cap %d exceeded", maximumStates)
			}
			nextDepth := node.depth + 1
			if nextDepth > maximumSearchDepth {
				return ArmResult{}, fmt.Errorf("search depth cap %d exceeded", maximumSearchDepth)
			}
			visited[next] = struct{}{}
			queue = append(queue, queueNode{state: next, depth: nextDepth})
		}
	}
	result.ReachableStates = len(visited)
	result.TotalViolations = result.UnsafeAdmit + result.DuplicateOrResurrected + result.PrematureRelease + result.WindowViolation
	return result, nil
}

// enumerateActions returns the fixed, deterministic action order for a state.
// Arm rules are applied by applyAction, not by changing the action list.
func enumerateActions(state State) []Action {
	actions := make([]Action, 0, 32)
	for card := 0; card < cardCount; card++ {
		for snapshot := SnapshotState(0); snapshot < snapshotStateCount; snapshot++ {
			if snapshot == state.Cards[card] {
				continue
			}
			actions = append(actions, Action{Kind: actionSnapshotUpdate, Card: card, Snapshot: snapshot})
		}
	}
	if state.NowTick < maximumClockTick {
		actions = append(actions, Action{Kind: actionAdvanceTick})
	}
	for pod := 0; pod < podCount; pod++ {
		if state.Pods[pod].Phase == phaseNone {
			for card := 0; card < cardCount; card++ {
				actions = append(actions, Action{Kind: actionAdmit, Pod: pod, Card: card})
			}
		}
		if state.Pods[pod].Phase == phasePending {
			actions = append(actions, Action{Kind: actionActivate, Pod: pod})
		}
		if isActive(state.Pods[pod].Phase) {
			if !hasPodGone(state.Pods[pod].Phase) {
				actions = append(actions, Action{Kind: actionObservePodGone, Pod: pod})
			}
			if !hasDeviceReleased(state.Pods[pod].Phase) {
				actions = append(actions, Action{Kind: actionObserveDeviceReleased, Pod: pod})
			}
		}
		if isLive(state.Pods[pod].Phase) {
			actions = append(actions,
				Action{Kind: actionCompleteReleased, Pod: pod},
				Action{Kind: actionCompleteExpired, Pod: pod},
				Action{Kind: actionCompleteFailed, Pod: pod},
			)
			if state.NowTick >= scheduledEnd(state.Pods[pod]) {
				actions = append(actions, Action{Kind: actionReclaimDue, Pod: pod})
			}
		}
	}
	return actions
}

func snapshotGateAccepts(snapshot SnapshotState) bool {
	switch snapshot {
	case snapshotFreshFull:
		return true
	default:
		return false
	}
}

func snapshotFeasibilityAccepts(snapshot SnapshotState) bool {
	// All abstract snapshots keep declared free memory 2048 MiB and zero used
	// slices. The flagged-stale snapshot also fails feasibility because the
	// card carries the stale flag; the age, future, and declared-stale modes
	// fail only the gate.
	return snapshot != snapshotStaleFlag
}

func snapshotMeasuredFreeMiB(snapshot SnapshotState) int64 {
	if snapshot == snapshotFreshShort {
		return 512
	}
	return cardMemoryMiB
}

func liveCapacityFits(state State, card int, addSlices int, addMemoryMiB int64) bool {
	slices := addSlices
	memoryMiB := addMemoryMiB
	for pod := 0; pod < podCount; pod++ {
		podState := state.Pods[pod]
		if !isLive(podState.Phase) || int(podState.Card) != card {
			continue
		}
		slices += requestSlices
		memoryMiB += requestMemoryMiB
	}
	return slices <= cardSlices && memoryMiB <= cardMemoryMiB
}

func gateAcceptsRequest(snapshot SnapshotState) bool {
	return snapshotGateAccepts(snapshot) &&
		snapshotMeasuredFreeMiB(snapshot)-gateMarginMiB >= requestMemoryMiB &&
		cardSlices >= requestSlices && cardMemoryMiB >= requestMemoryMiB
}

func admitAllowed(arm Arm, state State, pod int, card int) bool {
	if state.Pods[pod].Phase != phaseNone {
		return false
	}
	snapshot := state.Cards[card]
	gate := gateAcceptsRequest(snapshot)
	feasible := snapshotFeasibilityAccepts(snapshot) && cardSlices >= requestSlices && cardMemoryMiB >= requestMemoryMiB
	capacity := liveCapacityFits(state, card, requestSlices, requestMemoryMiB)
	switch arm {
	case armContract, armReleaseWithoutUnprepare:
		return gate && feasible && capacity
	case armIgnoreGate:
		return feasible && capacity
	case armIgnoreCommitments:
		return gate && feasible
	default:
		return false
	}
}

func applyAction(arm Arm, state State, action Action) (State, bool) {
	switch action.Kind {
	case actionSnapshotUpdate:
		if state.Cards[action.Card] == action.Snapshot {
			return state, false
		}
		state.Cards[action.Card] = action.Snapshot
		return state, true
	case actionAdvanceTick:
		if state.NowTick >= maximumClockTick {
			return state, false
		}
		state.NowTick++
		return state, true
	case actionAdmit:
		if !admitAllowed(arm, state, action.Pod, action.Card) {
			return state, false
		}
		state.Pods[action.Pod] = PodState{Phase: phasePending, Card: int8(action.Card), ReservationTick: state.NowTick}
		return state, true
	case actionActivate:
		if state.Pods[action.Pod].Phase != phasePending {
			return state, false
		}
		state.Pods[action.Pod].Phase = phaseActive
		return state, true
	case actionObservePodGone:
		phase := state.Pods[action.Pod].Phase
		if !isActive(phase) || hasPodGone(phase) {
			return state, false
		}
		if hasDeviceReleased(phase) {
			state.Pods[action.Pod].Phase = phaseActiveEvidenced
		} else {
			state.Pods[action.Pod].Phase = phaseActivePodGone
		}
		return state, true
	case actionObserveDeviceReleased:
		phase := state.Pods[action.Pod].Phase
		if !isActive(phase) || hasDeviceReleased(phase) {
			return state, false
		}
		if hasPodGone(phase) {
			state.Pods[action.Pod].Phase = phaseActiveEvidenced
		} else {
			state.Pods[action.Pod].Phase = phaseActiveDeviceReleased
		}
		return state, true
	case actionCompleteReleased, actionCompleteExpired, actionCompleteFailed:
		return completeLease(arm, state, action)
	case actionReclaimDue:
		podState := state.Pods[action.Pod]
		if !isLive(podState.Phase) || state.NowTick < scheduledEnd(podState) {
			return state, false
		}
		switch podState.Phase {
		case phasePending:
			state.Pods[action.Pod] = PodState{Phase: phaseExpired, Card: -1}
			return state, true
		default:
			if arm != armReleaseWithoutUnprepare {
				return state, false
			}
			state.Pods[action.Pod] = PodState{Phase: phaseExpired, Card: -1}
			return state, true
		}
	default:
		return state, false
	}
}

func completeLease(arm Arm, state State, action Action) (State, bool) {
	podState := state.Pods[action.Pod]
	if !isLive(podState.Phase) {
		return state, false
	}
	if isActive(podState.Phase) && podState.Phase != phaseActiveEvidenced && arm != armReleaseWithoutUnprepare {
		return state, false
	}
	var target PodPhase
	switch action.Kind {
	case actionCompleteReleased:
		target = phaseReleased
	case actionCompleteExpired:
		target = phaseExpired
	case actionCompleteFailed:
		target = phaseFailed
	default:
		return state, false
	}
	state.Pods[action.Pod] = PodState{Phase: target, Card: -1}
	return state, true
}

// recordViolations counts invariant violations on one explored transition.
func recordViolations(result *ArmResult, action Action, previous State, next State) {
	// C1: an admission must satisfy the gate and feasibility on the snapshot.
	if action.Kind == actionAdmit {
		snapshot := previous.Cards[action.Card]
		if !gateAcceptsRequest(snapshot) || !snapshotFeasibilityAccepts(snapshot) {
			result.UnsafeAdmit++
		}
	}

	// C2: a terminal lease cannot return to a live phase, and an admission
	// cannot push live lease commitments on one card beyond capacity.
	resurrected := false
	for pod := 0; pod < podCount; pod++ {
		if isTerminal(previous.Pods[pod].Phase) && next.Pods[pod].Phase != previous.Pods[pod].Phase {
			resurrected = true
		}
	}
	newOvercommit := action.Kind == actionAdmit &&
		!liveCapacityExceeded(previous) && liveCapacityExceeded(next)
	if resurrected || newOvercommit {
		result.DuplicateOrResurrected++
	}

	// C3: active release requires both pod_gone and device_released evidence;
	// terminal states are absorbing.
	premature := false
	for pod := 0; pod < podCount; pod++ {
		oldPhase := previous.Pods[pod].Phase
		newPhase := next.Pods[pod].Phase
		if oldPhase == newPhase {
			continue
		}
		if isActive(oldPhase) && isTerminal(newPhase) && oldPhase != phaseActiveEvidenced {
			premature = true
		}
		if isTerminal(oldPhase) {
			premature = true
		}
	}
	if premature {
		result.PrematureRelease++
	}

	// C5: an active lease without a hard end is never returned at its planned
	// end; admission/activation windows must fit the card timeline.
	windowViolation := false
	if action.Kind == actionReclaimDue {
		oldPhase := previous.Pods[action.Pod].Phase
		newPhase := next.Pods[action.Pod].Phase
		if isActive(oldPhase) && isTerminal(newPhase) {
			windowViolation = true
		}
	}
	if action.Kind == actionAdmit || action.Kind == actionActivate {
		if !windowCapacityExceeded(previous) && windowCapacityExceeded(next) {
			windowViolation = true
		}
	}
	if windowViolation {
		result.WindowViolation++
	}
}

func liveUsageOnCard(state State, card int) (int, int64) {
	slices := 0
	var memoryMiB int64
	for pod := 0; pod < podCount; pod++ {
		podState := state.Pods[pod]
		if isLive(podState.Phase) && int(podState.Card) == card {
			slices += requestSlices
			memoryMiB += requestMemoryMiB
		}
	}
	return slices, memoryMiB
}

func liveCapacityExceeded(state State) bool {
	for card := 0; card < cardCount; card++ {
		slices, memoryMiB := liveUsageOnCard(state, card)
		if slices > cardSlices || memoryMiB > cardMemoryMiB {
			return true
		}
	}
	return false
}

func windowCapacityExceeded(state State) bool {
	for card := 0; card < cardCount; card++ {
		for tick := minimumClockTick; tick <= maximumClockTick+scheduledTicks; tick++ {
			slices := 0
			var memoryMiB int64
			for pod := 0; pod < podCount; pod++ {
				podState := state.Pods[pod]
				if int(podState.Card) != card || !isLive(podState.Phase) {
					continue
				}
				if !occupiesAt(podState, state.NowTick, tick) {
					continue
				}
				slices += requestSlices
				memoryMiB += requestMemoryMiB
			}
			if slices > cardSlices || memoryMiB > cardMemoryMiB {
				return true
			}
		}
	}
	return false
}

func occupiesAt(podState PodState, nowTick int8, tick int) bool {
	start := int(podState.ReservationTick)
	switch podState.Phase {
	case phasePending:
		if tick < start {
			return false
		}
		if nowTick >= int8(start+scheduledTicks) {
			// A pending lease past its planned end still holds until an
			// explicit terminal transition is observed.
			return true
		}
		return tick < start+scheduledTicks
	default:
		if isActive(podState.Phase) {
			return tick >= start
		}
		return false
	}
}

func scheduledEnd(podState PodState) int8 {
	return podState.ReservationTick + scheduledTicks
}

func isLive(phase PodPhase) bool {
	return phase == phasePending || isActive(phase)
}

func isActive(phase PodPhase) bool {
	return phase == phaseActive || phase == phaseActivePodGone ||
		phase == phaseActiveDeviceReleased || phase == phaseActiveEvidenced
}

func isTerminal(phase PodPhase) bool {
	return phase == phaseReleased || phase == phaseExpired || phase == phaseFailed
}

func hasPodGone(phase PodPhase) bool {
	return phase == phaseActivePodGone || phase == phaseActiveEvidenced
}

func hasDeviceReleased(phase PodPhase) bool {
	return phase == phaseActiveDeviceReleased || phase == phaseActiveEvidenced
}

func renderResults(results []ArmResult) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(resultHeader); err != nil {
		return nil, err
	}
	for _, result := range results {
		row := []string{
			string(result.Arm),
			strconv.Itoa(result.ReachableStates),
			strconv.Itoa(result.Transitions),
			strconv.Itoa(result.MaximumDepth),
			strconv.Itoa(result.UnsafeAdmit),
			strconv.Itoa(result.DuplicateOrResurrected),
			strconv.Itoa(result.PrematureRelease),
			strconv.Itoa(result.WindowViolation),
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

func writeResults(path string, results []ArmResult) error {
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
