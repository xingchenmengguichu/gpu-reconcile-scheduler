package main

import "fmt"

// durablePolicyState models one sticky strict-evidence policy and one active
// lease that can attempt a terminal transition. Reopen restores durable policy
// without any other mutation; the terminal guard must still block a missing
// evidence record.
type durablePolicyState struct {
	EverEnabled      bool
	Enabled          bool
	Reopened         bool
	Done             bool
	TerminalEvidence bool
}

type durablePolicyActionKind uint8

const (
	durablePolicyActionEnable durablePolicyActionKind = iota
	durablePolicyActionReopen
	durablePolicyActionObserveEvidence
	durablePolicyActionTerminalize
)

type durablePolicyAction struct {
	Kind durablePolicyActionKind
}

func durablePolicyInitialState() durablePolicyState {
	return durablePolicyState{}
}

func enumerateDurablePolicyActions(state durablePolicyState) []durablePolicyAction {
	if state.Done {
		return nil
	}
	actions := make([]durablePolicyAction, 0, 4)
	if !state.EverEnabled {
		actions = append(actions, durablePolicyAction{Kind: durablePolicyActionEnable})
	}
	if !state.Reopened {
		actions = append(actions, durablePolicyAction{Kind: durablePolicyActionReopen})
	}
	if !state.TerminalEvidence {
		actions = append(actions, durablePolicyAction{Kind: durablePolicyActionObserveEvidence})
	}
	actions = append(actions, durablePolicyAction{Kind: durablePolicyActionTerminalize})
	return actions
}

func applyDurablePolicyAction(arm string, state durablePolicyState, action durablePolicyAction) (durablePolicyState, bool) {
	switch action.Kind {
	case durablePolicyActionEnable:
		if state.Done || state.EverEnabled {
			return state, false
		}
		state.EverEnabled = true
		state.Enabled = true
		return state, true
	case durablePolicyActionReopen:
		if state.Done || state.Reopened {
			return state, false
		}
		state.Reopened = true
		if arm == armDropPolicyOnReopen && state.EverEnabled {
			state.Enabled = false
		}
		return state, true
	case durablePolicyActionObserveEvidence:
		if state.Done || state.TerminalEvidence {
			return state, false
		}
		state.TerminalEvidence = true
		return state, true
	case durablePolicyActionTerminalize:
		if state.Done {
			return state, false
		}
		if arm != armAllowEvidenceFreeTerminal && state.Enabled && !state.TerminalEvidence {
			return state, false
		}
		state.Done = true
		return state, true
	default:
		return state, false
	}
}

func durablePolicyNextStates(arm string, state durablePolicyState) []durablePolicyState {
	actions := enumerateDurablePolicyActions(state)
	next := make([]durablePolicyState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyDurablePolicyAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func durablePolicyViolates(state durablePolicyState) bool {
	policyLost := state.EverEnabled && state.Reopened && !state.Enabled
	unsafeTerminal := state.EverEnabled && state.Done && !state.TerminalEvidence
	return policyLost || unsafeTerminal
}

func runDurablePolicy(arm string) (searchStats, error) {
	switch arm {
	case armContract, armDropPolicyOnReopen, armAllowEvidenceFreeTerminal:
	default:
		return searchStats{}, fmt.Errorf("unknown durable_policy arm %q", arm)
	}
	return explore(
		durablePolicyInitialState(),
		func(state durablePolicyState) []durablePolicyState { return durablePolicyNextStates(arm, state) },
		durablePolicyViolates,
	)
}
