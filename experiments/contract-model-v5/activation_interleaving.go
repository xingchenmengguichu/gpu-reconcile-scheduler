package main

import "fmt"

type activationInterleaveState struct {
	Checked       bool
	SnapshotGen   uint8
	DeviceGen     uint8
	CheckSnapshot uint8
	CheckDevice   uint8
	Active        bool
	Rejected      bool
}

func activationInterleaveInitialState() activationInterleaveState {
	return activationInterleaveState{SnapshotGen: 1, DeviceGen: 1}
}

func activationInterleaveAccepts(arm string, state activationInterleaveState) bool {
	snapshotOK := state.CheckSnapshot == state.SnapshotGen
	deviceOK := state.CheckDevice == state.DeviceGen
	switch arm {
	case armContract:
		return snapshotOK && deviceOK
	case armIgnoreActivationChange:
		return true
	case armIgnoreActivationDevice:
		return snapshotOK
	case armIgnoreActivationSnapshot:
		return deviceOK
	default:
		return false
	}
}

func activationInterleaveNextStates(arm string, state activationInterleaveState) []activationInterleaveState {
	if state.Active || state.Rejected {
		return nil
	}
	next := make([]activationInterleaveState, 0, 4)
	if !state.Checked {
		candidate := state
		candidate.Checked = true
		candidate.CheckSnapshot = state.SnapshotGen
		candidate.CheckDevice = state.DeviceGen
		next = append(next, candidate)
	}
	if state.SnapshotGen == 1 {
		candidate := state
		candidate.SnapshotGen = 2
		next = append(next, candidate)
	}
	if state.DeviceGen == 1 {
		candidate := state
		candidate.DeviceGen = 2
		next = append(next, candidate)
	}
	if state.Checked {
		candidate := state
		if activationInterleaveAccepts(arm, state) {
			candidate.Active = true
		} else {
			candidate.Rejected = true
		}
		next = append(next, candidate)
	}
	return next
}

func activationInterleaveViolates(state activationInterleaveState) bool {
	return state.Active &&
		(state.CheckSnapshot != state.SnapshotGen || state.CheckDevice != state.DeviceGen)
}

func runActivationInterleaving(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreActivationChange, armIgnoreActivationDevice, armIgnoreActivationSnapshot:
	default:
		return searchStats{}, fmt.Errorf("unknown activation_interleaving arm %q", arm)
	}
	return explore(
		activationInterleaveInitialState(),
		func(state activationInterleaveState) []activationInterleaveState {
			return activationInterleaveNextStates(arm, state)
		},
		activationInterleaveViolates,
	)
}
