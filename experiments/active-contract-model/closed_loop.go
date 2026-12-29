package main

import "fmt"

// The closed_loop model connects the gate, extender/scheduler path, lease-gate
// controller, independent observer, and admission authority for one card and
// one Pod. It is a finite abstraction over ticks 1..3 (1,000 ms each), one
// request (1 slice, 1,536 MiB), one card (2 slices, 2,048 MiB), a 128 MiB gate
// margin, one tick (1,000 ms) of sample and evidence freshness, and at most
// one lease slot. It is a bounded negative-control check, not a proof about
// production code or real hardware.
const (
	closedLoopClockMinimum    int8 = 1
	closedLoopClockMaximum    int8 = 3
	closedLoopMaximumAgeTicks int8 = 1
)

type closedLoopPhase uint8

const (
	closedLoopPhaseEmpty closedLoopPhase = iota
	closedLoopPhasePending
	closedLoopPhaseActive
	closedLoopPhaseReleased
)

type closedLoopAnnotation uint8

const (
	closedLoopAnnotationNone closedLoopAnnotation = iota
	closedLoopAnnotationMatching
	closedLoopAnnotationConflicting
	closedLoopAnnotationLost
)

type closedLoopState struct {
	Now              int8
	Phase            closedLoopPhase
	PodBoundAt       int8
	ActivationAt     int8
	PodGoneAt        int8
	DeviceReleasedAt int8
	Annotation       closedLoopAnnotation
	ObserverTracked  bool
	CardSampledAt    int8
	Scheduled        bool
	CapacityReturned bool
}

type closedLoopActionKind uint8

const (
	closedLoopActionAdvanceClock closedLoopActionKind = iota
	closedLoopActionRefreshSnapshot
	closedLoopActionReserve
	closedLoopActionBind
	closedLoopActionActivate
	closedLoopActionAnnotate
	closedLoopActionLoseAnnotation
	closedLoopActionConflictAnnotation
	closedLoopActionObservePodGone
	closedLoopActionObserveDeviceRelease
	closedLoopActionObserverRestart
	closedLoopActionObserverDiscover
	closedLoopActionSubmitEvidence
	closedLoopActionReturnCapacity
	closedLoopActionSchedulerFilter
	closedLoopActionSchedulerPreempt
)

type closedLoopEvidenceMode uint8

const (
	closedLoopEvidenceOrdered closedLoopEvidenceMode = iota
	closedLoopEvidenceMissingOrdered
	closedLoopEvidenceFuture
)

type closedLoopAction struct {
	Kind          closedLoopActionKind
	EvidenceMode  closedLoopEvidenceMode
	UseLegacyPath bool
}

func closedLoopInitialState() closedLoopState {
	return closedLoopState{
		Now:           closedLoopClockMinimum,
		Phase:         closedLoopPhaseEmpty,
		CardSampledAt: closedLoopClockMinimum,
	}
}

func closedLoopPhaseLive(phase closedLoopPhase) bool {
	return phase == closedLoopPhasePending || phase == closedLoopPhaseActive
}

func closedLoopSnapshotFresh(state closedLoopState) bool {
	if state.CardSampledAt <= 0 || state.CardSampledAt > state.Now {
		return false
	}
	return state.Now-state.CardSampledAt <= closedLoopMaximumAgeTicks
}

func closedLoopHasMatchingLiveLease(state closedLoopState) bool {
	return closedLoopPhaseLive(state.Phase) && state.PodBoundAt > 0
}

func closedLoopLowerBound(state closedLoopState) int8 {
	lower := state.PodBoundAt
	if state.ActivationAt > lower {
		lower = state.ActivationAt
	}
	return lower
}

func enumerateClosedLoopActions(state closedLoopState) []closedLoopAction {
	actions := make([]closedLoopAction, 0, 24)
	if state.Phase != closedLoopPhaseReleased {
		if state.Now < closedLoopClockMaximum {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionAdvanceClock})
		}
		if state.CardSampledAt != state.Now {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionRefreshSnapshot})
		}
	}
	if state.Phase == closedLoopPhaseEmpty && state.PodGoneAt == 0 && closedLoopSnapshotFresh(state) {
		actions = append(actions, closedLoopAction{Kind: closedLoopActionReserve})
	}
	if state.Phase == closedLoopPhasePending && state.PodBoundAt == 0 && state.PodGoneAt == 0 {
		actions = append(actions, closedLoopAction{Kind: closedLoopActionBind})
	}
	if state.Phase == closedLoopPhasePending && state.PodBoundAt > 0 && closedLoopSnapshotFresh(state) {
		actions = append(actions, closedLoopAction{Kind: closedLoopActionActivate})
	}
	if closedLoopPhaseLive(state.Phase) {
		if state.Phase == closedLoopPhaseActive && state.Annotation != closedLoopAnnotationMatching {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionAnnotate})
		}
		if state.Annotation != closedLoopAnnotationLost {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionLoseAnnotation})
		}
		if state.Annotation != closedLoopAnnotationConflicting {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionConflictAnnotation})
		}
		if state.PodGoneAt == 0 {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionObservePodGone})
		}
		if state.DeviceReleasedAt == 0 {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionObserveDeviceRelease})
		}
		if state.ObserverTracked {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionObserverRestart})
		} else if state.PodBoundAt > 0 {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionObserverDiscover})
		}
		if state.PodBoundAt > 0 && state.ObserverTracked && state.PodGoneAt > 0 && state.DeviceReleasedAt > 0 {
			for _, mode := range []closedLoopEvidenceMode{
				closedLoopEvidenceOrdered,
				closedLoopEvidenceMissingOrdered,
				closedLoopEvidenceFuture,
			} {
				actions = append(actions, closedLoopAction{Kind: closedLoopActionSubmitEvidence, EvidenceMode: mode})
			}
		}
		if !state.CapacityReturned {
			actions = append(actions, closedLoopAction{Kind: closedLoopActionReturnCapacity})
		}
	}
	if state.Phase == closedLoopPhaseReleased {
		actions = append(actions, closedLoopAction{Kind: closedLoopActionReturnCapacity})
	}
	if state.PodGoneAt == 0 && !state.Scheduled && closedLoopSnapshotFresh(state) {
		actions = append(actions,
			closedLoopAction{Kind: closedLoopActionSchedulerFilter, UseLegacyPath: false},
			closedLoopAction{Kind: closedLoopActionSchedulerFilter, UseLegacyPath: true},
		)
	}
	if state.PodGoneAt == 0 && !state.Scheduled {
		actions = append(actions, closedLoopAction{Kind: closedLoopActionSchedulerPreempt})
	}
	return actions
}

func closedLoopDiscover(arm string, state closedLoopState) (closedLoopState, bool, violationDelta) {
	if !closedLoopPhaseLive(state.Phase) || state.PodBoundAt == 0 || state.ObserverTracked {
		return state, false, violationDelta{}
	}
	delta := violationDelta{}
	tracked := true
	if arm == armClosedLoopObserverAnnotationsOnly {
		tracked = state.Annotation == closedLoopAnnotationMatching
		if !tracked && (state.PodGoneAt > 0 || state.Annotation == closedLoopAnnotationLost || state.Annotation == closedLoopAnnotationConflicting) {
			delta[counterClosedLoopObserverAnnotationLoss]++
			delta[counterClosedLoopViolation]++
		}
	}
	state.ObserverTracked = tracked
	return state, true, delta
}

func closedLoopTerminalize(state closedLoopState) closedLoopState {
	state.Phase = closedLoopPhaseReleased
	state.PodBoundAt = 0
	state.ActivationAt = 0
	state.PodGoneAt = 0
	state.DeviceReleasedAt = 0
	state.ObserverTracked = false
	return state
}

func closedLoopSubmitEvidence(arm string, state closedLoopState, mode closedLoopEvidenceMode) (closedLoopState, bool, violationDelta) {
	if !closedLoopPhaseLive(state.Phase) || state.PodBoundAt == 0 || !state.ObserverTracked ||
		state.PodGoneAt == 0 || state.DeviceReleasedAt == 0 {
		return state, false, violationDelta{}
	}
	podGoneAt := state.PodGoneAt
	deviceReleasedAt := state.DeviceReleasedAt
	switch mode {
	case closedLoopEvidenceMissingOrdered:
		podGoneAt = 0
		deviceReleasedAt = 0
	case closedLoopEvidenceFuture:
		deviceReleasedAt = state.Now + 1
	}
	lowerBound := closedLoopLowerBound(state)
	orderingViolation := podGoneAt <= 0 || deviceReleasedAt <= 0 ||
		podGoneAt < lowerBound || deviceReleasedAt < podGoneAt
	futureViolation := podGoneAt > state.Now || deviceReleasedAt > state.Now
	ageViolation := deviceReleasedAt > 0 && state.Now-deviceReleasedAt > closedLoopMaximumAgeTicks
	delta := violationDelta{}
	allowed := false
	switch {
	case !orderingViolation && !futureViolation && !ageViolation:
		allowed = true
	case arm == armClosedLoopEvidenceOrdering && orderingViolation && !futureViolation && !ageViolation:
		allowed = true
		delta[counterClosedLoopEvidenceOrdering]++
	case arm == armClosedLoopEvidenceFreshness && !orderingViolation && (futureViolation || ageViolation):
		allowed = true
		delta[counterClosedLoopEvidenceFreshness]++
	}
	if !allowed {
		return state, false, violationDelta{}
	}
	annotationConflict := state.Annotation == closedLoopAnnotationConflicting
	if annotationConflict {
		if arm != armClosedLoopAnnotationConflict {
			return state, false, violationDelta{}
		}
		delta[counterClosedLoopAnnotationConflict]++
	}
	if len(delta) > 0 {
		delta[counterClosedLoopViolation]++
	}
	return closedLoopTerminalize(state), true, delta
}

func applyClosedLoopAction(arm string, state closedLoopState, action closedLoopAction) (closedLoopState, bool, violationDelta) {
	switch action.Kind {
	case closedLoopActionAdvanceClock:
		if state.Phase == closedLoopPhaseReleased || state.Now >= closedLoopClockMaximum {
			return state, false, violationDelta{}
		}
		state.Now++
		return state, true, violationDelta{}
	case closedLoopActionRefreshSnapshot:
		if state.CardSampledAt == state.Now {
			return state, false, violationDelta{}
		}
		state.CardSampledAt = state.Now
		return state, true, violationDelta{}
	case closedLoopActionReserve:
		if state.Phase != closedLoopPhaseEmpty || state.PodGoneAt != 0 || !closedLoopSnapshotFresh(state) {
			return state, false, violationDelta{}
		}
		state.Phase = closedLoopPhasePending
		state.PodBoundAt = 0
		state.ActivationAt = 0
		state.Annotation = closedLoopAnnotationNone
		state.ObserverTracked = false
		return state, true, violationDelta{}
	case closedLoopActionBind:
		if state.Phase != closedLoopPhasePending || state.PodBoundAt != 0 || state.PodGoneAt != 0 {
			return state, false, violationDelta{}
		}
		state.PodBoundAt = state.Now
		return state, true, violationDelta{}
	case closedLoopActionActivate:
		if state.Phase != closedLoopPhasePending || state.PodBoundAt == 0 || !closedLoopSnapshotFresh(state) {
			return state, false, violationDelta{}
		}
		state.Phase = closedLoopPhaseActive
		state.ActivationAt = state.Now
		return state, true, violationDelta{}
	case closedLoopActionAnnotate:
		if state.Phase != closedLoopPhaseActive {
			return state, false, violationDelta{}
		}
		state.Annotation = closedLoopAnnotationMatching
		return state, true, violationDelta{}
	case closedLoopActionLoseAnnotation:
		if !closedLoopPhaseLive(state.Phase) {
			return state, false, violationDelta{}
		}
		state.Annotation = closedLoopAnnotationLost
		return state, true, violationDelta{}
	case closedLoopActionConflictAnnotation:
		if !closedLoopPhaseLive(state.Phase) {
			return state, false, violationDelta{}
		}
		state.Annotation = closedLoopAnnotationConflicting
		return state, true, violationDelta{}
	case closedLoopActionObservePodGone:
		if !closedLoopPhaseLive(state.Phase) || state.PodGoneAt != 0 {
			return state, false, violationDelta{}
		}
		state.PodGoneAt = state.Now
		return state, true, violationDelta{}
	case closedLoopActionObserveDeviceRelease:
		if !closedLoopPhaseLive(state.Phase) || state.DeviceReleasedAt != 0 {
			return state, false, violationDelta{}
		}
		state.DeviceReleasedAt = state.Now
		return state, true, violationDelta{}
	case closedLoopActionObserverRestart:
		if !state.ObserverTracked {
			return state, false, violationDelta{}
		}
		state.ObserverTracked = false
		return state, true, violationDelta{}
	case closedLoopActionObserverDiscover:
		return closedLoopDiscover(arm, state)
	case closedLoopActionSubmitEvidence:
		return closedLoopSubmitEvidence(arm, state, action.EvidenceMode)
	case closedLoopActionReturnCapacity:
		switch {
		case state.Phase == closedLoopPhaseReleased:
			if state.CapacityReturned {
				if arm != armClosedLoopCapacityDoubleReturn {
					return state, false, violationDelta{}
				}
				return state, true, violationDelta{
					counterClosedLoopCapacityDoubleReturn: 1,
					counterClosedLoopViolation:            1,
				}
			}
			state.CapacityReturned = true
			return state, true, violationDelta{}
		case closedLoopPhaseLive(state.Phase):
			if state.CapacityReturned || arm != armClosedLoopCapacityEarlyReturn {
				return state, false, violationDelta{}
			}
			state.CapacityReturned = true
			return state, true, violationDelta{
				counterClosedLoopCapacityEarlyReturn: 1,
				counterClosedLoopViolation:           1,
			}
		default:
			return state, false, violationDelta{}
		}
	case closedLoopActionSchedulerFilter:
		if state.PodGoneAt != 0 || state.Scheduled || !closedLoopSnapshotFresh(state) {
			return state, false, violationDelta{}
		}
		matching := closedLoopHasMatchingLiveLease(state)
		if !matching {
			if arm != armClosedLoopStrictPathBypass || !action.UseLegacyPath {
				return state, false, violationDelta{}
			}
			state.Scheduled = true
			return state, true, violationDelta{
				counterClosedLoopStrictPathBypass: 1,
				counterClosedLoopViolation:        1,
			}
		}
		state.Scheduled = true
		return state, true, violationDelta{}
	case closedLoopActionSchedulerPreempt:
		if state.PodGoneAt != 0 || state.Scheduled {
			return state, false, violationDelta{}
		}
		if arm != armClosedLoopPreemptBypass {
			return state, false, violationDelta{}
		}
		return state, true, violationDelta{
			counterClosedLoopPreemptBypass: 1,
			counterClosedLoopViolation:     1,
		}
	default:
		return state, false, violationDelta{}
	}
}

func runClosedLoopArm(arm string, limits searchLimits, result *Result) error {
	switch arm {
	case armContract, armClosedLoopObserverAnnotationsOnly, armClosedLoopAnnotationConflict,
		armClosedLoopEvidenceOrdering, armClosedLoopEvidenceFreshness,
		armClosedLoopStrictPathBypass, armClosedLoopPreemptBypass,
		armClosedLoopCapacityDoubleReturn, armClosedLoopCapacityEarlyReturn:
	default:
		return fmt.Errorf("unknown %s arm %q", modelClosedLoop, arm)
	}
	start := closedLoopInitialState()
	return explore(
		start,
		enumerateClosedLoopActions,
		func(state closedLoopState, action closedLoopAction) (closedLoopState, bool, violationDelta) {
			return applyClosedLoopAction(arm, state, action)
		},
		limits,
		result,
	)
}
