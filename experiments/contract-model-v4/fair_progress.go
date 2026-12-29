package main

import "fmt"

const (
	fairRequestCount = 2
	fairMaxSteps     = 8
)

type fairPhase uint8

const (
	fairQueued fairPhase = iota
	fairHeld
	fairActive
	fairWaiting
	fairTerminal
)

// fairProgressState is a bounded two-request controller. Turn implements a
// round-robin scheduler; a held request can either activate or enter waiting,
// where only an explicit timeout prevents starvation. Steps bounds every path.
type fairProgressState struct {
	Phases [fairRequestCount]fairPhase
	Turn   uint8
	Steps  uint8
}

type fairAction struct {
	Request int
	Next    fairPhase
	Stutter bool
}

func fairProgressInitialState() fairProgressState {
	return fairProgressState{Phases: [fairRequestCount]fairPhase{fairQueued, fairQueued}}
}

func fairAllTerminal(state fairProgressState) bool {
	for _, phase := range state.Phases {
		if phase != fairTerminal {
			return false
		}
	}
	return true
}

func fairFirstNonterminal(state fairProgressState, start int) int {
	for offset := 0; offset < fairRequestCount; offset++ {
		request := (start + offset) % fairRequestCount
		if state.Phases[request] != fairTerminal {
			return request
		}
	}
	return -1
}

func enumerateFairProgressActions(arm string, state fairProgressState) []fairAction {
	if state.Steps >= fairMaxSteps || fairAllTerminal(state) {
		return nil
	}
	if arm == armUnfairEnvironment {
		switch state.Phases[0] {
		case fairQueued:
			return []fairAction{{Request: 0, Next: fairHeld}}
		case fairHeld:
			return []fairAction{
				{Request: 0, Next: fairActive},
				{Request: 0, Next: fairWaiting},
			}
		case fairActive:
			return []fairAction{{Request: 0, Next: fairTerminal}}
		case fairWaiting:
			return []fairAction{{Request: 0, Next: fairTerminal}}
		case fairTerminal:
			return []fairAction{{Request: 0, Next: fairTerminal, Stutter: true}}
		default:
			return nil
		}
	}
	request := fairFirstNonterminal(state, int(state.Turn))
	if request < 0 {
		return nil
	}
	switch state.Phases[request] {
	case fairQueued:
		return []fairAction{{Request: request, Next: fairHeld}}
	case fairHeld:
		return []fairAction{
			{Request: request, Next: fairActive},
			{Request: request, Next: fairWaiting},
		}
	case fairActive:
		return []fairAction{{Request: request, Next: fairTerminal}}
	case fairWaiting:
		if arm == armNoTimeout {
			return []fairAction{{Request: request, Next: fairWaiting, Stutter: true}}
		}
		return []fairAction{{Request: request, Next: fairTerminal}}
	default:
		return nil
	}
}

func applyFairProgressAction(arm string, state fairProgressState, action fairAction) (fairProgressState, bool) {
	if state.Steps >= fairMaxSteps || fairAllTerminal(state) {
		return state, false
	}
	if action.Request < 0 || action.Request >= fairRequestCount {
		return state, false
	}
	if arm == armUnfairEnvironment {
		if action.Request != 0 {
			return state, false
		}
	} else {
		selected := fairFirstNonterminal(state, int(state.Turn))
		if selected < 0 || selected != action.Request {
			return state, false
		}
	}
	current := state.Phases[action.Request]
	switch {
	case current == fairTerminal:
		if arm != armUnfairEnvironment || !action.Stutter || action.Next != fairTerminal {
			return state, false
		}
	case action.Stutter:
		if current != fairWaiting || arm != armNoTimeout || action.Next != fairWaiting {
			return state, false
		}
	default:
		switch current {
		case fairQueued:
			if action.Next != fairHeld {
				return state, false
			}
		case fairHeld:
			if action.Next != fairActive && action.Next != fairWaiting {
				return state, false
			}
		case fairActive:
			if action.Next != fairTerminal {
				return state, false
			}
		case fairWaiting:
			if action.Next != fairTerminal {
				return state, false
			}
		default:
			return state, false
		}
	}
	next := state
	next.Phases[action.Request] = action.Next
	next.Steps++
	next.Turn = uint8((action.Request + 1) % fairRequestCount)
	return next, true
}

func fairProgressNextStates(arm string, state fairProgressState) []fairProgressState {
	actions := enumerateFairProgressActions(arm, state)
	next := make([]fairProgressState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyFairProgressAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

// fairProgressGuaranteed checks that every fair execution from state reaches
// a terminal state within fairMaxSteps. The transition graph is acyclic in
// Steps, so the memoized recursion terminates.
func fairProgressGuaranteed(arm string, state fairProgressState, memo map[fairProgressState]bool) bool {
	if fairAllTerminal(state) {
		return true
	}
	if state.Steps >= fairMaxSteps {
		return false
	}
	if value, ok := memo[state]; ok {
		return value
	}
	actions := enumerateFairProgressActions(arm, state)
	if len(actions) == 0 {
		memo[state] = false
		return false
	}
	result := true
	for _, action := range actions {
		next, applied := applyFairProgressAction(arm, state, action)
		if !applied || !fairProgressGuaranteed(arm, next, memo) {
			result = false
			break
		}
	}
	memo[state] = result
	return result
}

func runFairProgress(arm string) (searchStats, error) {
	switch arm {
	case armContract, armNoTimeout, armUnfairEnvironment:
	default:
		return searchStats{}, fmt.Errorf("unknown fair_progress arm %q", arm)
	}
	memo := make(map[fairProgressState]bool)
	return explore(
		fairProgressInitialState(),
		func(state fairProgressState) []fairProgressState { return fairProgressNextStates(arm, state) },
		func(state fairProgressState) bool { return !fairProgressGuaranteed(arm, state, memo) },
	)
}
