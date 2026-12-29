package main

import "fmt"

// replacePoolState models one DRA pool generation replacement with an old live
// claim on an exact device. The contract lets the stale old claim block a new
// allocation until it is released; the mutant ignores the stale claim.
type replacePoolState struct {
	PoolReplaced   bool
	OldClaimLive   bool
	NewDeviceClaim bool
}

type replacePoolActionKind uint8

const (
	replacePoolActionReplace replacePoolActionKind = iota
	replacePoolActionReleaseOld
	replacePoolActionAllocateNew
)

type replacePoolAction struct {
	Kind replacePoolActionKind
}

func replacePoolInitialState() replacePoolState {
	return replacePoolState{OldClaimLive: true}
}

func enumerateReplacePoolActions(state replacePoolState) []replacePoolAction {
	actions := make([]replacePoolAction, 0, 3)
	if !state.PoolReplaced {
		actions = append(actions, replacePoolAction{Kind: replacePoolActionReplace})
	}
	if state.OldClaimLive {
		actions = append(actions, replacePoolAction{Kind: replacePoolActionReleaseOld})
	}
	if state.PoolReplaced && !state.NewDeviceClaim {
		actions = append(actions, replacePoolAction{Kind: replacePoolActionAllocateNew})
	}
	return actions
}

func applyReplacePoolAction(arm string, state replacePoolState, action replacePoolAction) (replacePoolState, bool) {
	switch action.Kind {
	case replacePoolActionReplace:
		if state.PoolReplaced {
			return state, false
		}
		state.PoolReplaced = true
		return state, true
	case replacePoolActionReleaseOld:
		if !state.OldClaimLive {
			return state, false
		}
		state.OldClaimLive = false
		return state, true
	case replacePoolActionAllocateNew:
		if !state.PoolReplaced || state.NewDeviceClaim {
			return state, false
		}
		if arm != armIgnoreStaleClaim && state.OldClaimLive {
			return state, false
		}
		state.NewDeviceClaim = true
		return state, true
	default:
		return state, false
	}
}

func replacePoolNextStates(arm string, state replacePoolState) []replacePoolState {
	actions := enumerateReplacePoolActions(state)
	next := make([]replacePoolState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyReplacePoolAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func replacePoolViolates(state replacePoolState) bool {
	return state.NewDeviceClaim && state.OldClaimLive
}

func runReplacePool(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreStaleClaim:
	default:
		return searchStats{}, fmt.Errorf("unknown replacepool_stale arm %q", arm)
	}
	return explore(
		replacePoolInitialState(),
		func(state replacePoolState) []replacePoolState { return replacePoolNextStates(arm, state) },
		replacePoolViolates,
	)
}
