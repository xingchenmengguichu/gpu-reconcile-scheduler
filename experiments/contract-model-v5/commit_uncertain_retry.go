package main

import "fmt"

const (
	commitPhaseIdle      uint8 = 0
	commitPhaseInFlight  uint8 = 1
	commitPhaseUncertain uint8 = 2
	commitPhaseDone      uint8 = 3
)

type commitUncertainState struct {
	Phase     uint8
	Durable   bool
	Live      uint8
	Lost      bool
	Duplicate bool
}

func commitUncertainInitialState() commitUncertainState {
	return commitUncertainState{Phase: commitPhaseIdle}
}

func commitUncertainNextStates(arm string, state commitUncertainState) []commitUncertainState {
	next := make([]commitUncertainState, 0, 3)
	switch state.Phase {
	case commitPhaseIdle:
		candidate := state
		candidate.Phase = commitPhaseInFlight
		next = append(next, candidate)
	case commitPhaseInFlight:
		success := state
		success.Phase = commitPhaseDone
		success.Durable = true
		success.Live = 1
		next = append(next, success)

		uncertain := state
		uncertain.Phase = commitPhaseUncertain
		uncertain.Durable = true
		uncertain.Live = 1
		next = append(next, uncertain)

		failed := state
		failed.Phase = commitPhaseUncertain
		failed.Durable = false
		failed.Live = 0
		next = append(next, failed)
	case commitPhaseUncertain:
		candidate := state
		candidate.Phase = commitPhaseDone
		switch arm {
		case armDuplicateOnRetry:
			if !state.Durable {
				candidate.Durable = true
				candidate.Live = 1
			} else {
				candidate.Durable = true
				candidate.Live = 2
				candidate.Duplicate = true
			}
		case armDropDurableOnUncertain:
			if state.Durable {
				candidate.Durable = true
				candidate.Live = 0
				candidate.Lost = true
			} else {
				candidate.Durable = true
				candidate.Live = 1
			}
		default:
			if !state.Durable {
				candidate.Durable = true
				candidate.Live = 1
			}
		}
		next = append(next, candidate)
	}
	return next
}

func commitUncertainViolates(state commitUncertainState) bool {
	return state.Duplicate || state.Lost || state.Live > 1 ||
		(state.Durable && state.Live != 1)
}

func runCommitUncertainRetry(arm string) (searchStats, error) {
	switch arm {
	case armContract, armDuplicateOnRetry, armDropDurableOnUncertain:
	default:
		return searchStats{}, fmt.Errorf("unknown commit_uncertain_retry arm %q", arm)
	}
	return explore(
		commitUncertainInitialState(),
		func(state commitUncertainState) []commitUncertainState {
			return commitUncertainNextStates(arm, state)
		},
		commitUncertainViolates,
	)
}
