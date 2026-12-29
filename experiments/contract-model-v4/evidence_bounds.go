package main

import "fmt"

const (
	evidenceBoundsNowMax       int8 = 5
	evidenceBoundsTimestampMax int8 = 6
)

type evidenceBoundsProfile uint8

const (
	evidenceProfileActivationBeforeStart evidenceBoundsProfile = iota
	evidenceProfileStartBeforeActivation
	evidenceProfileEqual
	evidenceProfileLaterActivation
	evidenceProfileCount
)

func evidenceProfileBounds(profile evidenceBoundsProfile) (start, activation int8) {
	switch profile {
	case evidenceProfileActivationBeforeStart:
		return 3, 1
	case evidenceProfileStartBeforeActivation:
		return 1, 3
	case evidenceProfileEqual:
		return 2, 2
	case evidenceProfileLaterActivation:
		return 2, 4
	default:
		return 0, 0
	}
}

type evidenceBoundsPhase uint8

const (
	evidenceBoundsSetup evidenceBoundsPhase = iota
	evidenceBoundsActive
	evidenceBoundsTerminal
)

type evidenceBoundsState struct {
	Phase           evidenceBoundsPhase
	Profile         evidenceBoundsProfile
	Now             int8
	Start           int8
	Activation      int8
	PodSeen         bool
	PodTimestamp    int8
	DeviceSeen      bool
	DeviceTimestamp int8
}

type evidenceBoundsActionKind uint8

const (
	evidenceBoundsActionConfigure evidenceBoundsActionKind = iota
	evidenceBoundsActionAdvance
	evidenceBoundsActionObservePod
	evidenceBoundsActionObserveDevice
	evidenceBoundsActionComplete
)

type evidenceBoundsAction struct {
	Kind      evidenceBoundsActionKind
	Profile   evidenceBoundsProfile
	Timestamp int8
}

func evidenceBoundsInitialState() evidenceBoundsState {
	return evidenceBoundsState{Phase: evidenceBoundsSetup}
}

func enumerateEvidenceBoundsActions(state evidenceBoundsState) []evidenceBoundsAction {
	actions := make([]evidenceBoundsAction, 0, 20)
	switch state.Phase {
	case evidenceBoundsSetup:
		for profile := evidenceBoundsProfile(0); profile < evidenceProfileCount; profile++ {
			actions = append(actions, evidenceBoundsAction{Kind: evidenceBoundsActionConfigure, Profile: profile})
		}
	case evidenceBoundsActive:
		if state.Now < evidenceBoundsNowMax {
			actions = append(actions, evidenceBoundsAction{Kind: evidenceBoundsActionAdvance})
		}
		if !state.PodSeen {
			for timestamp := int8(0); timestamp <= evidenceBoundsTimestampMax; timestamp++ {
				actions = append(actions, evidenceBoundsAction{Kind: evidenceBoundsActionObservePod, Timestamp: timestamp})
			}
		}
		if !state.DeviceSeen {
			for timestamp := int8(0); timestamp <= evidenceBoundsTimestampMax; timestamp++ {
				actions = append(actions, evidenceBoundsAction{Kind: evidenceBoundsActionObserveDevice, Timestamp: timestamp})
			}
		}
		actions = append(actions, evidenceBoundsAction{Kind: evidenceBoundsActionComplete})
	}
	return actions
}

func evidenceBoundsContractTimestampValid(state evidenceBoundsState, timestamp int8) bool {
	if timestamp == 0 {
		return false
	}
	if timestamp < state.Start || timestamp < state.Activation || timestamp > state.Now {
		return false
	}
	return true
}

func evidenceBoundsContractEvidenceValid(state evidenceBoundsState) bool {
	return state.PodSeen && state.DeviceSeen &&
		evidenceBoundsContractTimestampValid(state, state.PodTimestamp) &&
		evidenceBoundsContractTimestampValid(state, state.DeviceTimestamp)
}

func evidenceBoundsTimestampValid(arm string, state evidenceBoundsState, timestamp int8) bool {
	if timestamp == 0 {
		return arm == armAcceptZeroEvidenceTimestamp
	}
	if timestamp < state.Start && arm != armAcceptPrestartEvidence {
		return false
	}
	if timestamp < state.Activation && arm != armAcceptBeforeActivationEvidence {
		return false
	}
	if timestamp > state.Now && arm != armAcceptFutureEvidence {
		return false
	}
	return true
}

func applyEvidenceBoundsAction(arm string, state evidenceBoundsState, action evidenceBoundsAction) (evidenceBoundsState, bool) {
	switch action.Kind {
	case evidenceBoundsActionConfigure:
		if state.Phase != evidenceBoundsSetup || action.Profile >= evidenceProfileCount {
			return state, false
		}
		start, activation := evidenceProfileBounds(action.Profile)
		state.Phase = evidenceBoundsActive
		state.Profile = action.Profile
		state.Now = 0
		state.Start = start
		state.Activation = activation
		state.PodSeen = false
		state.PodTimestamp = 0
		state.DeviceSeen = false
		state.DeviceTimestamp = 0
		return state, true
	case evidenceBoundsActionAdvance:
		if state.Phase != evidenceBoundsActive || state.Now >= evidenceBoundsNowMax {
			return state, false
		}
		state.Now++
		return state, true
	case evidenceBoundsActionObservePod:
		if state.Phase != evidenceBoundsActive || state.PodSeen ||
			action.Timestamp < 0 || action.Timestamp > evidenceBoundsTimestampMax {
			return state, false
		}
		state.PodSeen = true
		state.PodTimestamp = action.Timestamp
		return state, true
	case evidenceBoundsActionObserveDevice:
		if state.Phase != evidenceBoundsActive || state.DeviceSeen ||
			action.Timestamp < 0 || action.Timestamp > evidenceBoundsTimestampMax {
			return state, false
		}
		state.DeviceSeen = true
		state.DeviceTimestamp = action.Timestamp
		return state, true
	case evidenceBoundsActionComplete:
		if state.Phase != evidenceBoundsActive {
			return state, false
		}
		podOK := state.PodSeen && evidenceBoundsTimestampValid(arm, state, state.PodTimestamp)
		deviceOK := state.DeviceSeen && evidenceBoundsTimestampValid(arm, state, state.DeviceTimestamp)
		if arm == armIgnorePodGoneBit {
			podOK = true
		}
		if arm == armIgnoreDeviceReleasedBit {
			deviceOK = true
		}
		if !podOK || !deviceOK {
			return state, false
		}
		state.Phase = evidenceBoundsTerminal
		return state, true
	default:
		return state, false
	}
}

func evidenceBoundsNextStates(arm string, state evidenceBoundsState) []evidenceBoundsState {
	actions := enumerateEvidenceBoundsActions(state)
	next := make([]evidenceBoundsState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyEvidenceBoundsAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func evidenceBoundsViolates(state evidenceBoundsState) bool {
	return state.Phase == evidenceBoundsTerminal && !evidenceBoundsContractEvidenceValid(state)
}

func runEvidenceBounds(arm string) (searchStats, error) {
	switch arm {
	case armContract, armAcceptZeroEvidenceTimestamp, armAcceptPrestartEvidence,
		armAcceptBeforeActivationEvidence, armAcceptFutureEvidence,
		armIgnorePodGoneBit, armIgnoreDeviceReleasedBit:
	default:
		return searchStats{}, fmt.Errorf("unknown evidence_bounds arm %q", arm)
	}
	return explore(
		evidenceBoundsInitialState(),
		func(state evidenceBoundsState) []evidenceBoundsState { return evidenceBoundsNextStates(arm, state) },
		evidenceBoundsViolates,
	)
}
