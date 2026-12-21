package main

import "fmt"

const (
	progressNowMaximum   int8 = 4
	progressTimeoutTicks int8 = 2
	progressMaxAttempts  int8 = 1
)

type ProgressPhase uint8

const (
	progressPhasePlanned ProgressPhase = iota
	progressPhaseHeld
	progressPhaseActive
	progressPhaseCancelling
	progressPhaseCompleted
	progressPhaseCancelled
	progressPhaseRejected
)

type ProgressLease uint8

const (
	progressLeaseNone ProgressLease = iota
	progressLeasePending
	progressLeaseActive
	progressLeaseTerminal
)

type ProgressPod uint8

const (
	progressPodAbsent ProgressPod = iota
	progressPodUnscheduled
	progressPodRunning
	progressPodDeleting
	progressPodGone
)

type ProgressState struct {
	Now            int8
	Phase          ProgressPhase
	Lease          ProgressLease
	Pod            ProgressPod
	DeviceReleased bool
	Attempts       int8
	HoldStart      int8
}

type progressActionKind uint8

const (
	progressActionHoldScheduled progressActionKind = iota
	progressActionHoldUnscheduled
	progressActionAdvance
	progressActionActivate
	progressActionTimeoutReset
	progressActionRequestCancel
	progressActionObservePodGone
	progressActionObserveDeviceReleased
	progressActionCompleteActive
	progressActionFinishCancelPending
	progressActionFinishCancelActive
	progressActionResetAfterPodGone
	progressActionLeaseTerminalWhilePodLive
	progressActionResetWithLivePod
)

type progressAction struct {
	Kind progressActionKind
}

func progressInitialState() ProgressState {
	return ProgressState{Phase: progressPhasePlanned}
}

func progressIsTerminal(phase ProgressPhase) bool {
	return phase == progressPhaseCompleted || phase == progressPhaseCancelled || phase == progressPhaseRejected
}

func progressIsLiveLease(lease ProgressLease) bool {
	return lease == progressLeasePending || lease == progressLeaseActive
}

func enumerateProgressActions(state ProgressState) []progressAction {
	if progressIsTerminal(state.Phase) {
		return nil
	}
	actions := make([]progressAction, 0, 12)
	add := func(kind progressActionKind) {
		actions = append(actions, progressAction{Kind: kind})
	}
	switch state.Phase {
	case progressPhasePlanned:
		add(progressActionHoldScheduled)
		if state.Now+progressTimeoutTicks <= progressNowMaximum {
			add(progressActionHoldUnscheduled)
		}
	case progressPhaseHeld:
		switch state.Pod {
		case progressPodUnscheduled:
			if state.Now-state.HoldStart >= progressTimeoutTicks {
				add(progressActionTimeoutReset)
			}
		case progressPodRunning:
			if state.Lease == progressLeasePending {
				add(progressActionActivate)
			}
			if progressIsLiveLease(state.Lease) {
				add(progressActionRequestCancel)
				add(progressActionLeaseTerminalWhilePodLive)
			}
			add(progressActionObservePodGone)
			if state.Lease == progressLeaseTerminal {
				add(progressActionResetWithLivePod)
			}
		case progressPodGone:
			if state.Lease == progressLeasePending {
				add(progressActionResetAfterPodGone)
			}
			if state.Lease == progressLeaseTerminal {
				if !state.DeviceReleased {
					add(progressActionObserveDeviceReleased)
				} else {
					add(progressActionResetAfterPodGone)
				}
			}
		}
	case progressPhaseActive:
		switch state.Pod {
		case progressPodRunning:
			if progressIsLiveLease(state.Lease) {
				add(progressActionRequestCancel)
				add(progressActionLeaseTerminalWhilePodLive)
			}
			add(progressActionObservePodGone)
			if state.Lease == progressLeaseTerminal {
				add(progressActionResetWithLivePod)
			}
		case progressPodGone:
			if state.Lease == progressLeaseActive || state.Lease == progressLeaseTerminal {
				if !state.DeviceReleased {
					add(progressActionObserveDeviceReleased)
				} else if state.Lease == progressLeaseTerminal {
					add(progressActionCompleteActive)
				}
			}
		}
	case progressPhaseCancelling:
		switch state.Pod {
		case progressPodRunning, progressPodDeleting:
			add(progressActionObservePodGone)
		case progressPodGone:
			if state.Lease == progressLeasePending {
				add(progressActionFinishCancelPending)
			}
			if state.Lease == progressLeaseActive || state.Lease == progressLeaseTerminal {
				if !state.DeviceReleased {
					add(progressActionObserveDeviceReleased)
				} else if state.Lease == progressLeaseTerminal {
					add(progressActionFinishCancelActive)
				}
			}
		}
	}
	if state.Now < progressNowMaximum {
		add(progressActionAdvance)
	}
	return actions
}

func progressResetAttempt(state ProgressState) ProgressState {
	state.HoldStart = 0
	state.DeviceReleased = false
	state.Pod = progressPodAbsent
	state.Lease = progressLeaseNone
	if state.Attempts < progressMaxAttempts {
		state.Attempts++
		state.Phase = progressPhasePlanned
	} else {
		state.Phase = progressPhaseRejected
	}
	return state
}

func applyProgressAction(arm string, state ProgressState, action progressAction) (ProgressState, bool, violationDelta) {
	if progressIsTerminal(state.Phase) {
		return state, false, violationDelta{}
	}
	switch action.Kind {
	case progressActionHoldScheduled:
		if state.Phase != progressPhasePlanned {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseHeld
		state.Lease = progressLeasePending
		state.Pod = progressPodRunning
		state.DeviceReleased = false
		state.HoldStart = state.Now
		return state, true, violationDelta{}
	case progressActionHoldUnscheduled:
		if state.Phase != progressPhasePlanned || state.Now+progressTimeoutTicks > progressNowMaximum {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseHeld
		state.Lease = progressLeasePending
		state.Pod = progressPodUnscheduled
		state.DeviceReleased = false
		state.HoldStart = state.Now
		return state, true, violationDelta{}
	case progressActionAdvance:
		if state.Now >= progressNowMaximum {
			return state, false, violationDelta{}
		}
		state.Now++
		return state, true, violationDelta{}
	case progressActionActivate:
		if state.Phase != progressPhaseHeld || state.Lease != progressLeasePending || state.Pod != progressPodRunning {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseActive
		state.Lease = progressLeaseActive
		return state, true, violationDelta{}
	case progressActionTimeoutReset:
		if arm == armNoTimeout || state.Phase != progressPhaseHeld || state.Lease != progressLeasePending ||
			state.Pod != progressPodUnscheduled || state.Now-state.HoldStart < progressTimeoutTicks {
			return state, false, violationDelta{}
		}
		return progressResetAttempt(state), true, violationDelta{}
	case progressActionRequestCancel:
		if (state.Phase != progressPhaseHeld && state.Phase != progressPhaseActive) ||
			!progressIsLiveLease(state.Lease) || state.Pod != progressPodRunning {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseCancelling
		state.Pod = progressPodDeleting
		return state, true, violationDelta{}
	case progressActionObservePodGone:
		if (state.Phase != progressPhaseHeld && state.Phase != progressPhaseActive && state.Phase != progressPhaseCancelling) ||
			(state.Pod != progressPodRunning && state.Pod != progressPodDeleting) {
			return state, false, violationDelta{}
		}
		state.Pod = progressPodGone
		return state, true, violationDelta{}
	case progressActionObserveDeviceReleased:
		if (state.Phase != progressPhaseHeld && state.Phase != progressPhaseActive && state.Phase != progressPhaseCancelling) ||
			state.Pod != progressPodGone || state.DeviceReleased ||
			(state.Lease != progressLeaseActive && state.Lease != progressLeaseTerminal) {
			return state, false, violationDelta{}
		}
		state.DeviceReleased = true
		state.Lease = progressLeaseTerminal
		return state, true, violationDelta{}
	case progressActionCompleteActive:
		if state.Phase != progressPhaseActive || state.Lease != progressLeaseTerminal ||
			state.Pod != progressPodGone || !state.DeviceReleased {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseCompleted
		state.HoldStart = 0
		return state, true, violationDelta{}
	case progressActionFinishCancelPending:
		if state.Phase != progressPhaseCancelling || state.Lease != progressLeasePending || state.Pod != progressPodGone {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseCancelled
		state.Lease = progressLeaseTerminal
		state.HoldStart = 0
		return state, true, violationDelta{}
	case progressActionFinishCancelActive:
		if state.Phase != progressPhaseCancelling || state.Lease != progressLeaseTerminal ||
			state.Pod != progressPodGone || !state.DeviceReleased {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseCancelled
		state.HoldStart = 0
		return state, true, violationDelta{}
	case progressActionResetAfterPodGone:
		if state.Phase != progressPhaseHeld || state.Pod != progressPodGone {
			return state, false, violationDelta{}
		}
		if state.Lease == progressLeasePending {
			return progressResetAttempt(state), true, violationDelta{}
		}
		if state.Lease == progressLeaseTerminal && state.DeviceReleased {
			return progressResetAttempt(state), true, violationDelta{}
		}
		return state, false, violationDelta{}
	case progressActionLeaseTerminalWhilePodLive:
		if (state.Phase != progressPhaseHeld && state.Phase != progressPhaseActive) ||
			!progressIsLiveLease(state.Lease) || state.Pod != progressPodRunning {
			return state, false, violationDelta{}
		}
		state.Lease = progressLeaseTerminal
		return state, true, violationDelta{}
	case progressActionResetWithLivePod:
		if (state.Phase != progressPhaseHeld && state.Phase != progressPhaseActive) ||
			state.Lease != progressLeaseTerminal || state.Pod != progressPodRunning {
			return state, false, violationDelta{}
		}
		if arm != armIgnoreTerminalLivePod {
			return state, false, violationDelta{}
		}
		state.Phase = progressPhaseRejected
		state.HoldStart = 0
		return state, true, violationDelta{progressFailClosed: 1}
	default:
		return state, false, violationDelta{}
	}
}

func runProgressArm(arm string, result *Result) error {
	switch arm {
	case armContract, armNoTimeout, armIgnoreTerminalLivePod:
	default:
		return fmt.Errorf("unknown progress_queue arm %q", arm)
	}
	start := progressInitialState()
	return explore(
		start,
		enumerateProgressActions,
		func(state ProgressState, action progressAction) (ProgressState, bool, violationDelta) {
			return applyProgressAction(arm, state, action)
		},
		func(state ProgressState, appliedCount int) {
			if !progressIsTerminal(state.Phase) && appliedCount == 0 {
				result.ProgressDeadlock++
			}
		},
		result,
	)
}
