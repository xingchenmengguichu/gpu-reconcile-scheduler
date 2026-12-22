package main

import "fmt"

const sliceAccountingCapacity = 4

type sliceAccountingProfileIndex uint8

const (
	sliceProfileUnknownZero sliceAccountingProfileIndex = iota
	sliceProfileUnknownNonzero
	sliceProfileNegative
	sliceProfileOutOfRange
	sliceProfileHiddenMeasured
	sliceProfileCapacityFit
	sliceProfileSliceOverflow
	sliceProfileMemoryShortfall
	sliceProfileMemoryFit
	sliceProfileFullZeroRequest
	sliceProfileCount
)

type sliceAccountingProfile struct {
	Name               string
	MeasuredSliceKnown bool
	DeclaredUsedSlices int
	MeasuredUsedSlices int
	RequestSlices      int
	MeasuredFreeMiB    int64
	RequestMemoryMiB   int64
}

var sliceAccountingProfiles = []sliceAccountingProfile{
	{Name: "unknown_zero", MeasuredSliceKnown: false, DeclaredUsedSlices: 0, MeasuredUsedSlices: 0, RequestSlices: 1, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "unknown_nonzero", MeasuredSliceKnown: false, DeclaredUsedSlices: 0, MeasuredUsedSlices: 1, RequestSlices: 1, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "negative_measured", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: -1, RequestSlices: 1, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "out_of_range_measured", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 5, RequestSlices: 1, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "hidden_measured_occupancy", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 4, RequestSlices: 1, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "capacity_fit", MeasuredSliceKnown: true, DeclaredUsedSlices: 3, MeasuredUsedSlices: 3, RequestSlices: 1, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "slice_overflow", MeasuredSliceKnown: true, DeclaredUsedSlices: 3, MeasuredUsedSlices: 3, RequestSlices: 2, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "memory_shortfall_slices_fit", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 0, RequestSlices: 1, MeasuredFreeMiB: 1024, RequestMemoryMiB: 1536},
	{Name: "memory_fit", MeasuredSliceKnown: true, DeclaredUsedSlices: 0, MeasuredUsedSlices: 0, RequestSlices: 1, MeasuredFreeMiB: 2048, RequestMemoryMiB: 1536},
	{Name: "full_card_zero_request", MeasuredSliceKnown: true, DeclaredUsedSlices: 4, MeasuredUsedSlices: 4, RequestSlices: 0, MeasuredFreeMiB: 2048, RequestMemoryMiB: 0},
}

func sliceAccountingStrictAdmits(profile sliceAccountingProfile) bool {
	if profile.MeasuredFreeMiB < profile.RequestMemoryMiB {
		return false
	}
	if !profile.MeasuredSliceKnown {
		return false
	}
	if profile.MeasuredUsedSlices < 0 || profile.MeasuredUsedSlices > sliceAccountingCapacity {
		return false
	}
	if profile.RequestSlices < 0 || profile.RequestSlices > sliceAccountingCapacity-profile.MeasuredUsedSlices {
		return false
	}
	return true
}

func sliceAccountingAdmits(arm string, profile sliceAccountingProfile) bool {
	if arm == armIgnoreSliceAccounting || arm == armLegacyIgnoreSliceAccounting {
		return profile.MeasuredFreeMiB >= profile.RequestMemoryMiB
	}
	return sliceAccountingStrictAdmits(profile)
}

type sliceAccountingStage uint8

const (
	sliceAccountingInitial sliceAccountingStage = iota
	sliceAccountingSelected
	sliceAccountingAdmitted
)

type sliceAccountingState struct {
	Stage   sliceAccountingStage
	Profile sliceAccountingProfileIndex
}

type sliceAccountingActionKind uint8

const (
	sliceAccountingActionSelect sliceAccountingActionKind = iota
	sliceAccountingActionAdmit
)

type sliceAccountingAction struct {
	Kind    sliceAccountingActionKind
	Profile sliceAccountingProfileIndex
}

func sliceAccountingInitialState() sliceAccountingState {
	return sliceAccountingState{}
}

func enumerateSliceAccountingActions(state sliceAccountingState) []sliceAccountingAction {
	actions := make([]sliceAccountingAction, 0, sliceProfileCount)
	switch state.Stage {
	case sliceAccountingInitial:
		for profile := sliceAccountingProfileIndex(0); profile < sliceProfileCount; profile++ {
			actions = append(actions, sliceAccountingAction{Kind: sliceAccountingActionSelect, Profile: profile})
		}
	case sliceAccountingSelected:
		actions = append(actions, sliceAccountingAction{Kind: sliceAccountingActionAdmit})
	}
	return actions
}

func applySliceAccountingAction(arm string, state sliceAccountingState, action sliceAccountingAction) (sliceAccountingState, bool) {
	switch action.Kind {
	case sliceAccountingActionSelect:
		if state.Stage != sliceAccountingInitial || action.Profile >= sliceProfileCount {
			return state, false
		}
		state.Stage = sliceAccountingSelected
		state.Profile = action.Profile
		return state, true
	case sliceAccountingActionAdmit:
		if state.Stage != sliceAccountingSelected {
			return state, false
		}
		if !sliceAccountingAdmits(arm, sliceAccountingProfiles[state.Profile]) {
			return state, false
		}
		state.Stage = sliceAccountingAdmitted
		return state, true
	default:
		return state, false
	}
}

func sliceAccountingNextStates(arm string, state sliceAccountingState) []sliceAccountingState {
	actions := enumerateSliceAccountingActions(state)
	next := make([]sliceAccountingState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applySliceAccountingAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func sliceAccountingViolates(state sliceAccountingState) bool {
	return state.Stage == sliceAccountingAdmitted &&
		!sliceAccountingStrictAdmits(sliceAccountingProfiles[state.Profile])
}

func runSliceAccounting(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreSliceAccounting, armLegacyIgnoreSliceAccounting:
	default:
		return searchStats{}, fmt.Errorf("unknown slice_accounting arm %q", arm)
	}
	return explore(
		sliceAccountingInitialState(),
		func(state sliceAccountingState) []sliceAccountingState { return sliceAccountingNextStates(arm, state) },
		sliceAccountingViolates,
	)
}
