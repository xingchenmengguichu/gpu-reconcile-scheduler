package main

import "fmt"

const (
	activationWindowStart  int8 = 1
	activationWindowNowMax int8 = 4
)

type activationProfile uint8

const (
	activationProfileScheduledOnly activationProfile = iota
	activationProfileHardEarlier
	activationProfileHardEqual
	activationProfileHardLater
	activationProfileCount
)

// activationProfileTiming returns Start, scheduled end, and hard end (0 means
// absent). The hard end is independent of the scheduled end: earlier, equal,
// and later cases are all represented.
func activationProfileTiming(profile activationProfile) (start, scheduledEnd, hardEnd int8) {
	switch profile {
	case activationProfileScheduledOnly:
		return activationWindowStart, 2, 0
	case activationProfileHardEarlier:
		return activationWindowStart, 3, 2
	case activationProfileHardEqual:
		return activationWindowStart, 2, 2
	case activationProfileHardLater:
		return activationWindowStart, 3, 4
	default:
		return 0, 0, 0
	}
}

func activationContractAllows(profile activationProfile, now int8) bool {
	start, scheduledEnd, hardEnd := activationProfileTiming(profile)
	if now < start {
		return false
	}
	if now >= scheduledEnd {
		return false
	}
	if hardEnd > 0 && now >= hardEnd {
		return false
	}
	return true
}

type activationWindowState struct {
	Configured bool
	Profile    activationProfile
	Now        int8
	Activated  bool
}

type activationWindowActionKind uint8

const (
	activationWindowActionConfigure activationWindowActionKind = iota
	activationWindowActionAdvance
	activationWindowActionActivate
)

type activationWindowAction struct {
	Kind    activationWindowActionKind
	Profile activationProfile
}

func activationWindowInitialState() activationWindowState {
	return activationWindowState{}
}

func enumerateActivationWindowActions(state activationWindowState) []activationWindowAction {
	actions := make([]activationWindowAction, 0, 6)
	if state.Activated {
		return actions
	}
	if !state.Configured {
		for profile := activationProfile(0); profile < activationProfileCount; profile++ {
			actions = append(actions, activationWindowAction{Kind: activationWindowActionConfigure, Profile: profile})
		}
		return actions
	}
	if state.Now < activationWindowNowMax {
		actions = append(actions, activationWindowAction{Kind: activationWindowActionAdvance})
	}
	actions = append(actions, activationWindowAction{Kind: activationWindowActionActivate})
	return actions
}

func applyActivationWindowAction(arm string, state activationWindowState, action activationWindowAction) (activationWindowState, bool) {
	switch action.Kind {
	case activationWindowActionConfigure:
		if state.Configured || state.Activated || action.Profile >= activationProfileCount {
			return state, false
		}
		state.Configured = true
		state.Profile = action.Profile
		return state, true
	case activationWindowActionAdvance:
		if !state.Configured || state.Activated || state.Now >= activationWindowNowMax {
			return state, false
		}
		state.Now++
		return state, true
	case activationWindowActionActivate:
		if !state.Configured || state.Activated {
			return state, false
		}
		start, scheduledEnd, hardEnd := activationProfileTiming(state.Profile)
		if state.Now < start && arm != armIgnoreActivationStart {
			return state, false
		}
		if state.Now >= scheduledEnd && arm != armIgnoreScheduledEnd {
			return state, false
		}
		if hardEnd > 0 && state.Now >= hardEnd && arm != armIgnoreHardEnd {
			return state, false
		}
		state.Activated = true
		return state, true
	default:
		return state, false
	}
}

func activationWindowNextStates(arm string, state activationWindowState) []activationWindowState {
	actions := enumerateActivationWindowActions(state)
	next := make([]activationWindowState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyActivationWindowAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func activationWindowViolates(state activationWindowState) bool {
	return state.Activated && !activationContractAllows(state.Profile, state.Now)
}

func runActivationWindow(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreActivationStart, armIgnoreScheduledEnd, armIgnoreHardEnd:
	default:
		return searchStats{}, fmt.Errorf("unknown activation_window arm %q", arm)
	}
	return explore(
		activationWindowInitialState(),
		func(state activationWindowState) []activationWindowState {
			return activationWindowNextStates(arm, state)
		},
		activationWindowViolates,
	)
}
