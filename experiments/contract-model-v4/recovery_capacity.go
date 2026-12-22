package main

import "fmt"

type recoveryPhase uint8

const (
	recoveryEmpty recoveryPhase = iota
	recoveryPending
	recoveryActive
	recoveryReleased
	recoveryExpired
	recoveryFailed
)

func recoveryIsLive(phase recoveryPhase) bool {
	return phase == recoveryPending || phase == recoveryActive
}

func recoveryIsTerminal(phase recoveryPhase) bool {
	return phase == recoveryReleased || phase == recoveryExpired || phase == recoveryFailed
}

// recoveryState models one lease with volatile Live state, durable Durable
// state, crash freeze, and a one-shot capacity return.
type recoveryState struct {
	Live, Durable recoveryPhase
	Crashed       bool
	Returned      bool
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
)

type recoveryAction struct {
	Kind   recoveryActionKind
	Target recoveryPhase
}

func recoveryInitialState() recoveryState {
	return recoveryState{}
}

func enumerateRecoveryActions(state recoveryState) []recoveryAction {
	if state.Crashed {
		return []recoveryAction{{Kind: recoveryActionRestore}}
	}
	actions := make([]recoveryAction, 0, 12)
	if state.Live == recoveryEmpty && state.Durable == recoveryEmpty && !state.Returned {
		actions = append(actions, recoveryAction{Kind: recoveryActionCreatePending})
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
	if recoveryIsTerminal(state.Live) && !state.Returned {
		actions = append(actions, recoveryAction{Kind: recoveryActionReturnCapacity})
	}
	actions = append(actions, recoveryAction{Kind: recoveryActionCrash})
	return actions
}

func applyRecoveryAction(arm string, state recoveryState, action recoveryAction) (recoveryState, bool) {
	switch action.Kind {
	case recoveryActionCreatePending:
		if state.Crashed || state.Live != recoveryEmpty || state.Durable != recoveryEmpty || state.Returned {
			return state, false
		}
		state.Live = recoveryPending
		return state, true
	case recoveryActionPersist:
		if state.Crashed || state.Live == state.Durable {
			return state, false
		}
		state.Durable = state.Live
		return state, true
	case recoveryActionActivate:
		if state.Crashed || state.Live != recoveryPending {
			return state, false
		}
		state.Live = recoveryActive
		return state, true
	case recoveryActionRelease:
		if state.Crashed || !recoveryIsLive(state.Live) || !recoveryIsTerminal(action.Target) {
			return state, false
		}
		state.Live = action.Target
		return state, true
	case recoveryActionReturnCapacity:
		if state.Crashed || state.Returned || !recoveryIsTerminal(state.Live) {
			return state, false
		}
		durableTerminal := recoveryIsTerminal(state.Durable)
		if arm != armReturnWithoutDurableTerminal && !durableTerminal {
			return state, false
		}
		state.Returned = true
		return state, true
	case recoveryActionCrash:
		if state.Crashed {
			return state, false
		}
		state.Crashed = true
		return state, true
	case recoveryActionRestore:
		if !state.Crashed {
			return state, false
		}
		terminalDurable := recoveryIsTerminal(state.Durable)
		state.Crashed = false
		if arm == armRecoveryResurrectTerminal && terminalDurable {
			state.Live = recoveryActive
			return state, true
		}
		state.Live = state.Durable
		return state, true
	default:
		return state, false
	}
}

func recoveryNextStates(arm string, state recoveryState) []recoveryState {
	actions := enumerateRecoveryActions(state)
	next := make([]recoveryState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyRecoveryAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func recoveryViolates(state recoveryState) bool {
	return recoveryIsLive(state.Live) && state.Returned
}

func runRecoveryCapacity(arm string) (searchStats, error) {
	switch arm {
	case armContract, armReturnWithoutDurableTerminal, armRecoveryResurrectTerminal:
	default:
		return searchStats{}, fmt.Errorf("unknown recovery_capacity arm %q", arm)
	}
	return explore(
		recoveryInitialState(),
		func(state recoveryState) []recoveryState { return recoveryNextStates(arm, state) },
		recoveryViolates,
	)
}
