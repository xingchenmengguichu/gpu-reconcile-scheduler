package main

import "fmt"

type pendingReclaimSource uint8

const (
	pendingReclaimSourceEmpty pendingReclaimSource = iota
	pendingReclaimSourceUnknown
	pendingReclaimSourcePlacement
	pendingReclaimSourceDRA
)

type pendingReclaimProfileIndex uint8

const (
	pendingReclaimProfileExactEmpty pendingReclaimProfileIndex = iota
	pendingReclaimProfileExactUnknown
	pendingReclaimProfileExactPlacement
	pendingReclaimProfileExactDRA
	pendingReclaimProfileNonExactEmpty
	pendingReclaimProfileCount
)

type pendingReclaimProfileData struct {
	Exact  bool
	Source pendingReclaimSource
}

var pendingReclaimProfiles = []pendingReclaimProfileData{
	{Exact: true, Source: pendingReclaimSourceEmpty},
	{Exact: true, Source: pendingReclaimSourceUnknown},
	{Exact: true, Source: pendingReclaimSourcePlacement},
	{Exact: true, Source: pendingReclaimSourceDRA},
	{Exact: false, Source: pendingReclaimSourceEmpty},
}

type pendingReclaimState struct {
	Selected  bool
	Profile   pendingReclaimProfileIndex
	Idle      bool
	Reclaimed bool
}

type pendingReclaimActionKind uint8

const (
	pendingReclaimActionSelect pendingReclaimActionKind = iota
	pendingReclaimActionMarkIdle
	pendingReclaimActionReclaim
)

type pendingReclaimAction struct {
	Kind    pendingReclaimActionKind
	Profile pendingReclaimProfileIndex
}

func pendingReclaimInitialState() pendingReclaimState {
	return pendingReclaimState{}
}

func enumeratePendingReclaimActions(state pendingReclaimState) []pendingReclaimAction {
	if !state.Selected {
		actions := make([]pendingReclaimAction, 0, pendingReclaimProfileCount)
		for profile := pendingReclaimProfileIndex(0); profile < pendingReclaimProfileCount; profile++ {
			actions = append(actions, pendingReclaimAction{Kind: pendingReclaimActionSelect, Profile: profile})
		}
		return actions
	}
	if state.Reclaimed {
		return nil
	}
	actions := make([]pendingReclaimAction, 0, 2)
	if !state.Idle {
		actions = append(actions, pendingReclaimAction{Kind: pendingReclaimActionMarkIdle})
	}
	if state.Idle {
		actions = append(actions, pendingReclaimAction{Kind: pendingReclaimActionReclaim})
	}
	return actions
}

func pendingReclaimAllowsExactLease(arm string, source pendingReclaimSource) bool {
	switch arm {
	case armIgnoreExactDevicePendingGuard:
		return true
	case armSourceOnlyReclaimGuard:
		return source == pendingReclaimSourceEmpty || source == pendingReclaimSourceUnknown
	default:
		return false
	}
}

func applyPendingReclaimAction(arm string, state pendingReclaimState, action pendingReclaimAction) (pendingReclaimState, bool) {
	switch action.Kind {
	case pendingReclaimActionSelect:
		if state.Selected || action.Profile >= pendingReclaimProfileCount {
			return state, false
		}
		state.Selected = true
		state.Profile = action.Profile
		state.Idle = false
		state.Reclaimed = false
		return state, true
	case pendingReclaimActionMarkIdle:
		if !state.Selected || state.Idle || state.Reclaimed {
			return state, false
		}
		state.Idle = true
		return state, true
	case pendingReclaimActionReclaim:
		if !state.Selected || !state.Idle || state.Reclaimed {
			return state, false
		}
		profile := pendingReclaimProfiles[state.Profile]
		if profile.Exact && !pendingReclaimAllowsExactLease(arm, profile.Source) {
			return state, false
		}
		state.Reclaimed = true
		return state, true
	default:
		return state, false
	}
}

func pendingReclaimNextStates(arm string, state pendingReclaimState) []pendingReclaimState {
	actions := enumeratePendingReclaimActions(state)
	next := make([]pendingReclaimState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyPendingReclaimAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func pendingReclaimViolates(state pendingReclaimState) bool {
	if !state.Reclaimed {
		return false
	}
	return pendingReclaimProfiles[state.Profile].Exact
}

func runPendingReclaim(arm string) (searchStats, error) {
	switch arm {
	case armContract, armSourceOnlyReclaimGuard, armIgnoreExactDevicePendingGuard:
	default:
		return searchStats{}, fmt.Errorf("unknown pending_reclaim arm %q", arm)
	}
	return explore(
		pendingReclaimInitialState(),
		func(state pendingReclaimState) []pendingReclaimState { return pendingReclaimNextStates(arm, state) },
		pendingReclaimViolates,
	)
}
