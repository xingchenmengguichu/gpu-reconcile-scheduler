package main

import "fmt"

type dualChannelLeasePhase uint8

const (
	dualChannelPhasePending dualChannelLeasePhase = iota
	dualChannelPhaseActive
	dualChannelPhaseTerminal
)

type dualChannelProfile uint8

const (
	dualChannelPendingBothSamples dualChannelProfile = iota
	dualChannelDeclaredOlderMeasuredNewer
	dualChannelMeasuredOlderDeclaredNewer
	dualChannelActiveBoundary
	dualChannelBothSamplesNewer
	dualChannelLegacyFallbackTrue
	dualChannelLegacyFallbackFalse
	dualChannelEqualBoundary
	dualChannelTerminal
	dualChannelZeroActivationFallback
	dualChannelProfileCount
)

type dualChannelProfileData struct {
	Phase      dualChannelLeasePhase
	Activation int8
	Start      int8
	DeclaredAt int8
	MeasuredAt int8
}

var dualChannelProfiles = []dualChannelProfileData{
	{Phase: dualChannelPhasePending, DeclaredAt: 1, MeasuredAt: 1},
	{Phase: dualChannelPhaseActive, Activation: 2, Start: 1, DeclaredAt: 1, MeasuredAt: 3},
	{Phase: dualChannelPhaseActive, Activation: 2, Start: 1, DeclaredAt: 3, MeasuredAt: 1},
	{Phase: dualChannelPhaseActive, Activation: 2, Start: 1, DeclaredAt: 1, MeasuredAt: 1},
	{Phase: dualChannelPhaseActive, Activation: 2, Start: 1, DeclaredAt: 3, MeasuredAt: 3},
	{Phase: dualChannelPhaseActive, Activation: 2, Start: 1, DeclaredAt: 0, MeasuredAt: 1},
	{Phase: dualChannelPhaseActive, Activation: 2, Start: 1, DeclaredAt: 0, MeasuredAt: 3},
	{Phase: dualChannelPhaseActive, Activation: 2, Start: 1, DeclaredAt: 2, MeasuredAt: 2},
	{Phase: dualChannelPhaseTerminal, Activation: 2, Start: 1, DeclaredAt: 1, MeasuredAt: 1},
	{Phase: dualChannelPhaseActive, Activation: 0, Start: 2, DeclaredAt: 2, MeasuredAt: 2},
}

func dualChannelLeaseTime(profile dualChannelProfileData) int8 {
	at := profile.Activation
	if at <= 0 {
		at = profile.Start
	}
	return at
}

func dualChannelDeclaredSampleTime(profile dualChannelProfileData) int8 {
	if profile.DeclaredAt > 0 {
		return profile.DeclaredAt
	}
	return profile.MeasuredAt
}

func dualChannelOverlay(phase dualChannelLeasePhase, leaseTime, sampleTime int8) bool {
	switch phase {
	case dualChannelPhasePending:
		return true
	case dualChannelPhaseActive:
		return leaseTime >= sampleTime
	default:
		return false
	}
}

func dualChannelExpected(profile dualChannelProfileData) (declared, measured bool) {
	leaseTime := dualChannelLeaseTime(profile)
	return dualChannelOverlay(profile.Phase, leaseTime, dualChannelDeclaredSampleTime(profile)),
		dualChannelOverlay(profile.Phase, leaseTime, profile.MeasuredAt)
}

func dualChannelFlags(arm string, profile dualChannelProfileData) (declared, measured bool) {
	leaseTime := dualChannelLeaseTime(profile)
	declaredSample := dualChannelDeclaredSampleTime(profile)
	switch arm {
	case armDeclaredUsesMeasuredTime:
		declared = dualChannelOverlay(profile.Phase, leaseTime, profile.MeasuredAt)
		measured = dualChannelOverlay(profile.Phase, leaseTime, profile.MeasuredAt)
	case armMeasuredUsesDeclaredTime:
		declared = dualChannelOverlay(profile.Phase, leaseTime, declaredSample)
		measured = dualChannelOverlay(profile.Phase, leaseTime, declaredSample)
	case armIgnoreActivationTimestamp:
		declared = profile.Phase != dualChannelPhaseTerminal
		measured = profile.Phase != dualChannelPhaseTerminal
	case armIgnorePendingOverlay:
		declared = profile.Phase != dualChannelPhasePending && profile.Phase != dualChannelPhaseTerminal && leaseTime >= declaredSample
		measured = profile.Phase != dualChannelPhasePending && profile.Phase != dualChannelPhaseTerminal && leaseTime >= profile.MeasuredAt
	case armMissingDeclaredFallback:
		declared = dualChannelOverlay(profile.Phase, leaseTime, profile.DeclaredAt)
		measured = dualChannelOverlay(profile.Phase, leaseTime, profile.MeasuredAt)
	default:
		declared, measured = dualChannelExpected(profile)
	}
	return declared, measured
}

type dualChannelState struct {
	Evaluated       bool
	Profile         dualChannelProfile
	DeclaredOverlay bool
	MeasuredOverlay bool
}

type dualChannelAction struct {
	Profile dualChannelProfile
}

func dualChannelInitialState() dualChannelState {
	return dualChannelState{}
}

func enumerateDualChannelActions(state dualChannelState) []dualChannelAction {
	if state.Evaluated {
		return nil
	}
	actions := make([]dualChannelAction, 0, dualChannelProfileCount)
	for profile := dualChannelProfile(0); profile < dualChannelProfileCount; profile++ {
		actions = append(actions, dualChannelAction{Profile: profile})
	}
	return actions
}

func applyDualChannelAction(arm string, state dualChannelState, action dualChannelAction) (dualChannelState, bool) {
	if state.Evaluated || action.Profile >= dualChannelProfileCount {
		return state, false
	}
	state.Evaluated = true
	state.Profile = action.Profile
	state.DeclaredOverlay, state.MeasuredOverlay = dualChannelFlags(arm, dualChannelProfiles[action.Profile])
	return state, true
}

func dualChannelNextStates(arm string, state dualChannelState) []dualChannelState {
	actions := enumerateDualChannelActions(state)
	next := make([]dualChannelState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyDualChannelAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func dualChannelViolates(state dualChannelState) bool {
	if !state.Evaluated {
		return false
	}
	declared, measured := dualChannelExpected(dualChannelProfiles[state.Profile])
	return state.DeclaredOverlay != declared || state.MeasuredOverlay != measured
}

func runDualChannel(arm string) (searchStats, error) {
	switch arm {
	case armContract, armDeclaredUsesMeasuredTime, armMeasuredUsesDeclaredTime,
		armIgnoreActivationTimestamp, armIgnorePendingOverlay, armMissingDeclaredFallback:
	default:
		return searchStats{}, fmt.Errorf("unknown dual_channel arm %q", arm)
	}
	return explore(
		dualChannelInitialState(),
		func(state dualChannelState) []dualChannelState { return dualChannelNextStates(arm, state) },
		dualChannelViolates,
	)
}
