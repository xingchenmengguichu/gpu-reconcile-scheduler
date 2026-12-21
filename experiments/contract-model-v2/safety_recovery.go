package main

import "fmt"

type recoveryLeaseState uint8

const (
	recoveryEmpty recoveryLeaseState = iota
	recoveryPending
	recoveryActive
	recoveryReleased
	recoveryExpired
	recoveryFailed
)

func recoveryIsLive(state recoveryLeaseState) bool {
	return state == recoveryPending || state == recoveryActive
}

func recoveryIsTerminal(state recoveryLeaseState) bool {
	return state == recoveryReleased || state == recoveryExpired || state == recoveryFailed
}

type RecoveryState struct {
	Live             recoveryLeaseState
	Durable          recoveryLeaseState
	Crashed          bool
	CapacityReturned bool
	Claim            int8
}

type recoveryActionKind uint8

const (
	recoveryActionCreatePending recoveryActionKind = iota
	recoveryActionPersist
	recoveryActionActivate
	recoveryActionRelease
	recoveryActionReturnCapacity
	recoveryActionCrash
	recoveryActionRestore
	recoveryActionAdopt
	recoveryActionReplay
)

type recoveryAction struct {
	Kind   recoveryActionKind
	Claim  int8
	Target recoveryLeaseState
}

func recoveryInitialState() RecoveryState {
	return RecoveryState{}
}

func enumerateRecoveryActions(state RecoveryState) []recoveryAction {
	actions := make([]recoveryAction, 0, 16)
	if !state.Crashed {
		if state.Live == recoveryEmpty && state.Durable == recoveryEmpty &&
			state.Claim == 0 && !state.CapacityReturned {
			actions = append(actions,
				recoveryAction{Kind: recoveryActionCreatePending, Claim: 1},
				recoveryAction{Kind: recoveryActionCreatePending, Claim: 2},
			)
		}
		if state.Live != state.Durable {
			actions = append(actions, recoveryAction{Kind: recoveryActionPersist})
		}
		if state.Live == recoveryPending {
			actions = append(actions, recoveryAction{Kind: recoveryActionActivate})
		}
		if recoveryIsLive(state.Live) {
			actions = append(actions,
				recoveryAction{Kind: recoveryActionRelease, Target: recoveryReleased},
				recoveryAction{Kind: recoveryActionRelease, Target: recoveryExpired},
				recoveryAction{Kind: recoveryActionRelease, Target: recoveryFailed},
			)
		}
		if recoveryIsTerminal(state.Live) && !state.CapacityReturned {
			actions = append(actions, recoveryAction{Kind: recoveryActionReturnCapacity})
		}
		actions = append(actions, recoveryAction{Kind: recoveryActionCrash})
		if state.Claim != 0 && recoveryIsLive(state.Live) {
			actions = append(actions,
				recoveryAction{Kind: recoveryActionAdopt, Claim: 1},
				recoveryAction{Kind: recoveryActionAdopt, Claim: 2},
			)
		}
		if state.Claim != 0 && state.Live != recoveryEmpty {
			actions = append(actions,
				recoveryAction{Kind: recoveryActionReplay, Claim: 1},
				recoveryAction{Kind: recoveryActionReplay, Claim: 2},
			)
		}
	} else {
		actions = append(actions, recoveryAction{Kind: recoveryActionRestore})
	}
	return actions
}

func applyRecoveryAction(arm string, state RecoveryState, action recoveryAction) (RecoveryState, bool, violationDelta) {
	switch action.Kind {
	case recoveryActionCreatePending:
		if state.Crashed || state.Live != recoveryEmpty || state.Durable != recoveryEmpty ||
			state.Claim != 0 || state.CapacityReturned || (action.Claim != 1 && action.Claim != 2) {
			return state, false, violationDelta{}
		}
		state.Live = recoveryPending
		state.Claim = action.Claim
		return state, true, violationDelta{}
	case recoveryActionPersist:
		if state.Crashed || state.Live == state.Durable {
			return state, false, violationDelta{}
		}
		state.Durable = state.Live
		return state, true, violationDelta{}
	case recoveryActionActivate:
		if state.Crashed || state.Live != recoveryPending {
			return state, false, violationDelta{}
		}
		state.Live = recoveryActive
		return state, true, violationDelta{}
	case recoveryActionRelease:
		if state.Crashed || !recoveryIsLive(state.Live) || !recoveryIsTerminal(action.Target) {
			return state, false, violationDelta{}
		}
		state.Live = action.Target
		return state, true, violationDelta{}
	case recoveryActionReturnCapacity:
		if state.Crashed || state.CapacityReturned || !recoveryIsTerminal(state.Live) {
			return state, false, violationDelta{}
		}
		state.CapacityReturned = true
		return state, true, violationDelta{}
	case recoveryActionCrash:
		if state.Crashed {
			return state, false, violationDelta{}
		}
		state.Crashed = true
		return state, true, violationDelta{}
	case recoveryActionRestore:
		if !state.Crashed {
			return state, false, violationDelta{}
		}
		durableWasTerminal := recoveryIsTerminal(state.Durable)
		state.Crashed = false
		delta := violationDelta{}
		if durableWasTerminal && arm == armResurrectTerminalOnRestore {
			state.Live = recoveryActive
			delta.c2NonReinterpretation = 1
			delta.c2TerminalResurrection = 1
			return state, true, delta
		}
		state.Live = state.Durable
		return state, true, delta
	case recoveryActionAdopt:
		if state.Crashed || !recoveryIsLive(state.Live) || state.Claim == 0 ||
			(action.Claim != 1 && action.Claim != 2) {
			return state, false, violationDelta{}
		}
		if action.Claim == state.Claim {
			return state, true, violationDelta{}
		}
		if arm == armIgnoreReplayIdentity {
			state.Claim = action.Claim
			return state, true, violationDelta{
				c2NonReinterpretation:      1,
				c2IdentityReinterpretation: 1,
			}
		}
		return state, false, violationDelta{}
	case recoveryActionReplay:
		if state.Crashed || state.Live == recoveryEmpty || state.Claim == 0 ||
			(action.Claim != 1 && action.Claim != 2) {
			return state, false, violationDelta{}
		}
		if action.Claim == state.Claim {
			return state, true, violationDelta{}
		}
		if arm == armIgnoreReplayIdentity {
			state.Claim = action.Claim
			return state, true, violationDelta{
				c2NonReinterpretation:      1,
				c2IdentityReinterpretation: 1,
			}
		}
		return state, false, violationDelta{}
	default:
		return state, false, violationDelta{}
	}
}

func runRecoveryArm(arm string, result *Result) error {
	switch arm {
	case armContract, armResurrectTerminalOnRestore, armIgnoreReplayIdentity:
	default:
		return fmt.Errorf("unknown safety_recovery arm %q", arm)
	}
	start := recoveryInitialState()
	return explore(
		start,
		enumerateRecoveryActions,
		func(state RecoveryState, action recoveryAction) (RecoveryState, bool, violationDelta) {
			return applyRecoveryAction(arm, state, action)
		},
		nil,
		result,
	)
}
