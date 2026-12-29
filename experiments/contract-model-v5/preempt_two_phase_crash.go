package main

import "fmt"

const (
	preemptPhaseActive   uint8 = 0
	preemptPhaseDraining uint8 = 1
	preemptPhaseTerminal uint8 = 2
)

type preemptTwoPhaseState struct {
	Phase            uint8
	PodGone          bool
	DeviceReleased   bool
	TerminalDurable  bool
	CapacityReturned bool
	Crashed          bool
	Restored         bool
}

func preemptTwoPhaseInitialState() preemptTwoPhaseState {
	return preemptTwoPhaseState{Phase: preemptPhaseActive}
}

func preemptTerminalEvidenceComplete(arm string, state preemptTwoPhaseState) bool {
	switch arm {
	case armFreeOnPodGoneOnly:
		return state.PodGone
	default:
		return state.PodGone && state.DeviceReleased
	}
}

func preemptTwoPhaseNextStates(arm string, state preemptTwoPhaseState) []preemptTwoPhaseState {
	next := make([]preemptTwoPhaseState, 0, 7)
	if state.Phase == preemptPhaseActive {
		candidate := state
		candidate.Phase = preemptPhaseDraining
		next = append(next, candidate)
	}
	if state.Phase == preemptPhaseDraining {
		if !state.PodGone {
			candidate := state
			candidate.PodGone = true
			next = append(next, candidate)
		}
		if !state.DeviceReleased {
			candidate := state
			candidate.DeviceReleased = true
			next = append(next, candidate)
		}
		if preemptTerminalEvidenceComplete(arm, state) {
			candidate := state
			candidate.Phase = preemptPhaseTerminal
			next = append(next, candidate)
		}
	}
	if state.Phase == preemptPhaseTerminal && !state.TerminalDurable {
		candidate := state
		candidate.TerminalDurable = true
		next = append(next, candidate)
	}
	if state.Phase == preemptPhaseTerminal && !state.CapacityReturned {
		returnAllowed := state.TerminalDurable
		if arm == armFreeBeforeTerminalDurable || arm == armFreeOnPodGoneOnly {
			returnAllowed = true
		}
		if returnAllowed {
			candidate := state
			candidate.CapacityReturned = true
			next = append(next, candidate)
		}
	}
	if !state.Crashed {
		candidate := state
		candidate.Crashed = true
		if candidate.Phase == preemptPhaseTerminal && !candidate.TerminalDurable {
			candidate.Phase = preemptPhaseActive
			candidate.PodGone = false
			candidate.DeviceReleased = false
		} else if candidate.Phase == preemptPhaseDraining {
			candidate.PodGone = false
			candidate.DeviceReleased = false
		}
		next = append(next, candidate)
	}
	if state.Crashed {
		candidate := state
		candidate.Crashed = false
		candidate.Restored = true
		if candidate.TerminalDurable {
			if arm == armEvictionResurrect {
				candidate.Phase = preemptPhaseActive
			} else {
				candidate.Phase = preemptPhaseTerminal
			}
		} else {
			candidate.Phase = preemptPhaseActive
			candidate.PodGone = false
			candidate.DeviceReleased = false
		}
		next = append(next, candidate)
	}
	return next
}

func preemptTwoPhaseViolates(state preemptTwoPhaseState) bool {
	if state.CapacityReturned &&
		(!state.TerminalDurable || !state.PodGone || !state.DeviceReleased || state.Phase != preemptPhaseTerminal) {
		return true
	}
	return state.Restored && state.TerminalDurable && state.Phase == preemptPhaseActive
}

func runPreemptTwoPhaseCrash(arm string) (searchStats, error) {
	switch arm {
	case armContract, armFreeOnPodGoneOnly, armFreeBeforeTerminalDurable, armEvictionResurrect:
	default:
		return searchStats{}, fmt.Errorf("unknown preempt_two_phase_crash arm %q", arm)
	}
	return explore(
		preemptTwoPhaseInitialState(),
		func(state preemptTwoPhaseState) []preemptTwoPhaseState {
			return preemptTwoPhaseNextStates(arm, state)
		},
		preemptTwoPhaseViolates,
	)
}
