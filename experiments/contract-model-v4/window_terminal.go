package main

import "fmt"

const (
	windowTerminalNowMax    int8 = 3
	windowTerminalSpanTicks int8 = 1
)

type windowTerminalPhase uint8

const (
	windowTerminalEmpty windowTerminalPhase = iota
	windowTerminalPending
	windowTerminalActive
	windowTerminalDone
)

type windowTerminalState struct {
	Now            int8
	Phase          windowTerminalPhase
	Start, End     int8
	HardEnd        bool
	PodGone        bool
	DeviceReleased bool
}

type windowTerminalActionKind uint8

const (
	windowTerminalActionHold windowTerminalActionKind = iota
	windowTerminalActionActivate
	windowTerminalActionObservePodGone
	windowTerminalActionObserveDeviceReleased
	windowTerminalActionComplete
	windowTerminalActionAdvance
)

type windowTerminalAction struct {
	Kind    windowTerminalActionKind
	HardEnd bool
}

func windowTerminalInitialState() windowTerminalState {
	return windowTerminalState{}
}

func enumerateWindowTerminalActions(state windowTerminalState) []windowTerminalAction {
	actions := make([]windowTerminalAction, 0, 8)
	switch state.Phase {
	case windowTerminalEmpty:
		if state.Now < windowTerminalNowMax {
			actions = append(actions, windowTerminalAction{Kind: windowTerminalActionHold})
		}
	case windowTerminalPending:
		if state.Now >= state.Start && state.Now < state.End {
			actions = append(actions,
				windowTerminalAction{Kind: windowTerminalActionActivate, HardEnd: false},
				windowTerminalAction{Kind: windowTerminalActionActivate, HardEnd: true},
			)
		}
	case windowTerminalActive:
		if !state.PodGone {
			actions = append(actions, windowTerminalAction{Kind: windowTerminalActionObservePodGone})
		}
		if !state.DeviceReleased {
			actions = append(actions, windowTerminalAction{Kind: windowTerminalActionObserveDeviceReleased})
		}
		if state.PodGone && state.DeviceReleased {
			actions = append(actions, windowTerminalAction{Kind: windowTerminalActionComplete})
		}
	}
	if state.Now < windowTerminalNowMax {
		actions = append(actions, windowTerminalAction{Kind: windowTerminalActionAdvance})
	}
	return actions
}

func applyWindowTerminalAction(arm string, state windowTerminalState, action windowTerminalAction) (windowTerminalState, bool) {
	switch action.Kind {
	case windowTerminalActionHold:
		if state.Phase != windowTerminalEmpty || state.Now >= windowTerminalNowMax {
			return state, false
		}
		state.Phase = windowTerminalPending
		state.Start = state.Now
		state.End = state.Now + windowTerminalSpanTicks
		return state, true
	case windowTerminalActionActivate:
		if state.Phase != windowTerminalPending || state.Now < state.Start || state.Now >= state.End {
			return state, false
		}
		state.Phase = windowTerminalActive
		state.HardEnd = action.HardEnd
		state.PodGone = false
		state.DeviceReleased = false
		return state, true
	case windowTerminalActionObservePodGone:
		if state.Phase != windowTerminalActive || state.PodGone {
			return state, false
		}
		state.PodGone = true
		return state, true
	case windowTerminalActionObserveDeviceReleased:
		if state.Phase != windowTerminalActive || state.DeviceReleased {
			return state, false
		}
		state.DeviceReleased = true
		return state, true
	case windowTerminalActionComplete:
		if state.Phase != windowTerminalActive || !state.PodGone || !state.DeviceReleased {
			return state, false
		}
		state.Phase = windowTerminalDone
		return state, true
	case windowTerminalActionAdvance:
		if state.Now >= windowTerminalNowMax {
			return state, false
		}
		state.Now++
		return state, true
	default:
		return state, false
	}
}

func windowTerminalNextStates(arm string, state windowTerminalState) []windowTerminalState {
	actions := enumerateWindowTerminalActions(state)
	next := make([]windowTerminalState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyWindowTerminalAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

// windowTerminalOccupied reports whether an active nonterminal lease still
// blocks the one-unit card. Contract occupancy is unconditional until a
// terminal transition; the mutants free it at hard end or on evidence alone.
func windowTerminalOccupied(arm string, state windowTerminalState) bool {
	if state.Phase != windowTerminalActive {
		return false
	}
	switch arm {
	case armFreeAtHardEnd:
		return !(state.HardEnd && state.Now >= state.End)
	case armFreeWithEvidenceBeforeTerminal:
		return !(state.HardEnd && state.Now >= state.End && state.PodGone && state.DeviceReleased)
	default:
		return true
	}
}

func windowTerminalViolates(arm string, state windowTerminalState) bool {
	return state.Phase == windowTerminalActive && !windowTerminalOccupied(arm, state)
}

func runWindowTerminal(arm string) (searchStats, error) {
	switch arm {
	case armContract, armFreeAtHardEnd, armFreeWithEvidenceBeforeTerminal:
	default:
		return searchStats{}, fmt.Errorf("unknown window_terminal arm %q", arm)
	}
	return explore(
		windowTerminalInitialState(),
		func(state windowTerminalState) []windowTerminalState { return windowTerminalNextStates(arm, state) },
		func(state windowTerminalState) bool { return windowTerminalViolates(arm, state) },
	)
}
