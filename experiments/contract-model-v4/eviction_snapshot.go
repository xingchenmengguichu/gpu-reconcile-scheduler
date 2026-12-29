package main

import "fmt"

type evictionPhase uint8

const (
	evictionNone evictionPhase = iota
	evictionActive
	evictionEvicting
	evictionTerminal
)

type evictionSnapshotState struct {
	Live            evictionPhase
	Durable         evictionPhase
	Returned        bool
	SnapshotSaved   bool
	SnapshotPhase   evictionPhase
	SnapshotCorrupt bool
	Crashed         bool
	Closed          bool
	UnsafeRestore   bool
}

type evictionSnapshotActionKind uint8

const (
	evictionSnapshotActionBeginEvict evictionSnapshotActionKind = iota
	evictionSnapshotActionPersistEvicting
	evictionSnapshotActionTerminalize
	evictionSnapshotActionPersistTerminal
	evictionSnapshotActionReturnCapacity
	evictionSnapshotActionSaveSnapshot
	evictionSnapshotActionCorruptSnapshot
	evictionSnapshotActionCrash
	evictionSnapshotActionRestore
)

type evictionSnapshotAction struct {
	Kind evictionSnapshotActionKind
}

func evictionSnapshotInitialState() evictionSnapshotState {
	return evictionSnapshotState{Live: evictionActive, Durable: evictionActive}
}

func enumerateEvictionSnapshotActions(state evictionSnapshotState) []evictionSnapshotAction {
	if state.Closed {
		return nil
	}
	if state.Crashed {
		return []evictionSnapshotAction{{Kind: evictionSnapshotActionRestore}}
	}
	actions := make([]evictionSnapshotAction, 0, 9)
	if state.Live == evictionActive {
		actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionBeginEvict})
	}
	if state.Live == evictionEvicting && state.Durable == evictionActive {
		actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionPersistEvicting})
	}
	if state.Live == evictionEvicting {
		actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionTerminalize})
	}
	if state.Live == evictionTerminal && state.Durable == evictionEvicting {
		actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionPersistTerminal})
	}
	if state.Live == evictionTerminal && !state.Returned {
		actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionReturnCapacity})
	}
	if !state.SnapshotSaved {
		actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionSaveSnapshot})
	}
	if state.SnapshotSaved && !state.SnapshotCorrupt {
		actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionCorruptSnapshot})
	}
	actions = append(actions, evictionSnapshotAction{Kind: evictionSnapshotActionCrash})
	return actions
}

func evictionSnapshotContractValid(state evictionSnapshotState) bool {
	if !state.SnapshotSaved || state.SnapshotCorrupt || state.SnapshotPhase != state.Durable {
		return false
	}
	if state.Returned && state.Durable != evictionTerminal {
		return false
	}
	return true
}

func evictionSnapshotAcceptableIgnoringCorrupt(state evictionSnapshotState) bool {
	if !state.SnapshotSaved || state.SnapshotPhase != state.Durable {
		return false
	}
	if state.Returned && state.Durable != evictionTerminal {
		return false
	}
	return true
}

func evictionSnapshotAcceptableIgnoringPhase(state evictionSnapshotState) bool {
	if !state.SnapshotSaved || state.SnapshotCorrupt {
		return false
	}
	if state.Returned && state.Durable != evictionTerminal {
		return false
	}
	return true
}

func applyEvictionSnapshotAction(arm string, state evictionSnapshotState, action evictionSnapshotAction) (evictionSnapshotState, bool) {
	if state.Closed {
		return state, false
	}
	switch action.Kind {
	case evictionSnapshotActionBeginEvict:
		if state.Crashed || state.Live != evictionActive {
			return state, false
		}
		state.Live = evictionEvicting
		return state, true
	case evictionSnapshotActionPersistEvicting:
		if state.Crashed || state.Live != evictionEvicting || state.Durable != evictionActive {
			return state, false
		}
		state.Durable = evictionEvicting
		return state, true
	case evictionSnapshotActionTerminalize:
		if state.Crashed || state.Live != evictionEvicting {
			return state, false
		}
		state.Live = evictionTerminal
		return state, true
	case evictionSnapshotActionPersistTerminal:
		if state.Crashed || state.Live != evictionTerminal || state.Durable != evictionEvicting {
			return state, false
		}
		state.Durable = evictionTerminal
		return state, true
	case evictionSnapshotActionReturnCapacity:
		if state.Crashed || state.Returned || state.Live != evictionTerminal {
			return state, false
		}
		if arm != armReturnBeforeTerminalPersisted && state.Durable != evictionTerminal {
			return state, false
		}
		state.Returned = true
		return state, true
	case evictionSnapshotActionSaveSnapshot:
		if state.Crashed || state.SnapshotSaved {
			return state, false
		}
		state.SnapshotSaved = true
		state.SnapshotPhase = state.Live
		state.SnapshotCorrupt = false
		return state, true
	case evictionSnapshotActionCorruptSnapshot:
		if state.Crashed || !state.SnapshotSaved || state.SnapshotCorrupt {
			return state, false
		}
		state.SnapshotCorrupt = true
		return state, true
	case evictionSnapshotActionCrash:
		if state.Crashed {
			return state, false
		}
		state.Crashed = true
		return state, true
	case evictionSnapshotActionRestore:
		if !state.Crashed {
			return state, false
		}
		validContract := evictionSnapshotContractValid(state)
		accepted := false
		liveAfter := state.SnapshotPhase
		switch arm {
		case armContract:
			accepted = validContract
		case armAcceptStaleSnapshot:
			accepted = evictionSnapshotAcceptableIgnoringPhase(state)
		case armAcceptCorruptSnapshot:
			accepted = evictionSnapshotAcceptableIgnoringCorrupt(state)
		case armEvictionResurrectTerminal:
			accepted = validContract
			if accepted && state.SnapshotPhase == evictionTerminal {
				liveAfter = evictionActive
			}
		}
		state.Crashed = false
		if !accepted {
			state.Closed = true
			state.Live = evictionNone
			return state, true
		}
		state.Live = liveAfter
		if !validContract {
			state.UnsafeRestore = true
		}
		return state, true
	default:
		return state, false
	}
}

func evictionSnapshotNextStates(arm string, state evictionSnapshotState) []evictionSnapshotState {
	actions := enumerateEvictionSnapshotActions(state)
	next := make([]evictionSnapshotState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyEvictionSnapshotAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func evictionSnapshotViolates(state evictionSnapshotState) bool {
	if state.UnsafeRestore {
		return true
	}
	if state.Returned && state.Durable != evictionTerminal {
		return true
	}
	if state.Returned && (state.Live == evictionActive || state.Live == evictionEvicting) {
		return true
	}
	if state.Durable == evictionTerminal && (state.Live == evictionActive || state.Live == evictionEvicting) {
		return true
	}
	return false
}

func runEvictionSnapshot(arm string) (searchStats, error) {
	switch arm {
	case armContract, armReturnBeforeTerminalPersisted, armAcceptStaleSnapshot,
		armAcceptCorruptSnapshot, armEvictionResurrectTerminal:
	default:
		return searchStats{}, fmt.Errorf("unknown eviction_snapshot arm %q", arm)
	}
	return explore(
		evictionSnapshotInitialState(),
		func(state evictionSnapshotState) []evictionSnapshotState {
			return evictionSnapshotNextStates(arm, state)
		},
		evictionSnapshotViolates,
	)
}
