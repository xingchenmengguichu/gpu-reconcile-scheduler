package main

import "fmt"

const (
	replayEvidenceStoredPodGone             = true
	replayEvidenceStoredDeviceReleased      = true
	replayEvidenceStoredTick           int8 = 2
)

type replayEvidenceOffer struct {
	PodGone        bool
	DeviceReleased bool
	Tick           int8
}

var replayEvidenceOffers = []replayEvidenceOffer{
	{PodGone: true, DeviceReleased: true, Tick: 2},   // exact match
	{PodGone: false, DeviceReleased: true, Tick: 2},  // PodGone bit mismatch
	{PodGone: true, DeviceReleased: false, Tick: 2},  // DeviceReleased bit mismatch
	{PodGone: true, DeviceReleased: true, Tick: 1},   // timestamp mismatch
	{PodGone: false, DeviceReleased: false, Tick: 0}, // missing evidence
}

const (
	replayOfferMatching uint8 = iota
	replayOfferPodMismatch
	replayOfferDeviceMismatch
	replayOfferTimestampMismatch
	replayOfferMissing
)

type replayEvidenceState struct {
	Replayed     bool
	ReplayPod    bool
	ReplayDevice bool
	ReplayTick   int8
}

type replayEvidenceAction struct {
	Offer uint8
}

func replayEvidenceInitialState() replayEvidenceState {
	return replayEvidenceState{}
}

func enumerateReplayEvidenceActions(state replayEvidenceState) []replayEvidenceAction {
	if state.Replayed {
		return nil
	}
	actions := make([]replayEvidenceAction, 0, len(replayEvidenceOffers))
	for offer := uint8(0); offer < uint8(len(replayEvidenceOffers)); offer++ {
		actions = append(actions, replayEvidenceAction{Offer: offer})
	}
	return actions
}

func replayEvidenceAccepts(arm string, offer replayEvidenceOffer) bool {
	matches := offer.PodGone == replayEvidenceStoredPodGone &&
		offer.DeviceReleased == replayEvidenceStoredDeviceReleased &&
		offer.Tick == replayEvidenceStoredTick
	switch arm {
	case armContract:
		return matches
	case armReplayBitMismatch:
		return offer.Tick == replayEvidenceStoredTick
	case armReplayTimestampMismatch:
		return offer.PodGone == replayEvidenceStoredPodGone &&
			offer.DeviceReleased == replayEvidenceStoredDeviceReleased
	case armReplayMissingEvidence:
		return matches || (!offer.PodGone && !offer.DeviceReleased && offer.Tick == 0)
	default:
		return false
	}
}

func applyReplayEvidenceAction(arm string, state replayEvidenceState, action replayEvidenceAction) (replayEvidenceState, bool) {
	if state.Replayed || int(action.Offer) >= len(replayEvidenceOffers) {
		return state, false
	}
	offer := replayEvidenceOffers[action.Offer]
	if !replayEvidenceAccepts(arm, offer) {
		return state, false
	}
	state.Replayed = true
	state.ReplayPod = offer.PodGone
	state.ReplayDevice = offer.DeviceReleased
	state.ReplayTick = offer.Tick
	return state, true
}

func replayEvidenceNextStates(arm string, state replayEvidenceState) []replayEvidenceState {
	actions := enumerateReplayEvidenceActions(state)
	next := make([]replayEvidenceState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyReplayEvidenceAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func replayEvidenceViolates(state replayEvidenceState) bool {
	if !state.Replayed {
		return false
	}
	return state.ReplayPod != replayEvidenceStoredPodGone ||
		state.ReplayDevice != replayEvidenceStoredDeviceReleased ||
		state.ReplayTick != replayEvidenceStoredTick
}

func runReplayEvidence(arm string) (searchStats, error) {
	switch arm {
	case armContract, armReplayBitMismatch, armReplayTimestampMismatch, armReplayMissingEvidence:
	default:
		return searchStats{}, fmt.Errorf("unknown replay_evidence arm %q", arm)
	}
	return explore(
		replayEvidenceInitialState(),
		func(state replayEvidenceState) []replayEvidenceState { return replayEvidenceNextStates(arm, state) },
		replayEvidenceViolates,
	)
}
