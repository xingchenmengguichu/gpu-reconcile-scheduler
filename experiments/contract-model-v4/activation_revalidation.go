package main

import "fmt"

const (
	activationRevalidationReservedSnapshotGen uint8 = 1
	activationRevalidationReservedDeviceGen   uint8 = 1
	activationRevalidationChangedSnapshotGen  uint8 = 2
	activationRevalidationChangedDeviceGen    uint8 = 2
)

type activationRevalidationState struct {
	SnapshotGen uint8
	DeviceGen   uint8
	Activated   bool
}

type activationRevalidationActionKind uint8

const (
	activationRevalidationActionChangeSnapshot activationRevalidationActionKind = iota
	activationRevalidationActionChangeDevice
	activationRevalidationActionActivate
)

type activationRevalidationAction struct {
	Kind activationRevalidationActionKind
}

func activationRevalidationInitialState() activationRevalidationState {
	return activationRevalidationState{
		SnapshotGen: activationRevalidationReservedSnapshotGen,
		DeviceGen:   activationRevalidationReservedDeviceGen,
	}
}

func enumerateActivationRevalidationActions(state activationRevalidationState) []activationRevalidationAction {
	if state.Activated {
		return nil
	}
	actions := make([]activationRevalidationAction, 0, 3)
	if state.SnapshotGen == activationRevalidationReservedSnapshotGen {
		actions = append(actions, activationRevalidationAction{Kind: activationRevalidationActionChangeSnapshot})
	}
	if state.DeviceGen == activationRevalidationReservedDeviceGen {
		actions = append(actions, activationRevalidationAction{Kind: activationRevalidationActionChangeDevice})
	}
	actions = append(actions, activationRevalidationAction{Kind: activationRevalidationActionActivate})
	return actions
}

func applyActivationRevalidationAction(arm string, state activationRevalidationState, action activationRevalidationAction) (activationRevalidationState, bool) {
	switch action.Kind {
	case activationRevalidationActionChangeSnapshot:
		if state.Activated || state.SnapshotGen != activationRevalidationReservedSnapshotGen {
			return state, false
		}
		state.SnapshotGen = activationRevalidationChangedSnapshotGen
		return state, true
	case activationRevalidationActionChangeDevice:
		if state.Activated || state.DeviceGen != activationRevalidationReservedDeviceGen {
			return state, false
		}
		state.DeviceGen = activationRevalidationChangedDeviceGen
		return state, true
	case activationRevalidationActionActivate:
		if state.Activated {
			return state, false
		}
		if arm != armIgnoreSnapshotChange && state.SnapshotGen != activationRevalidationReservedSnapshotGen {
			return state, false
		}
		if arm != armIgnoreDeviceChange && state.DeviceGen != activationRevalidationReservedDeviceGen {
			return state, false
		}
		state.Activated = true
		return state, true
	default:
		return state, false
	}
}

func activationRevalidationNextStates(arm string, state activationRevalidationState) []activationRevalidationState {
	actions := enumerateActivationRevalidationActions(state)
	next := make([]activationRevalidationState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyActivationRevalidationAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func activationRevalidationViolates(state activationRevalidationState) bool {
	return state.Activated &&
		(state.SnapshotGen != activationRevalidationReservedSnapshotGen ||
			state.DeviceGen != activationRevalidationReservedDeviceGen)
}

func runActivationRevalidation(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreSnapshotChange, armIgnoreDeviceChange:
	default:
		return searchStats{}, fmt.Errorf("unknown activation_revalidation arm %q", arm)
	}
	return explore(
		activationRevalidationInitialState(),
		func(state activationRevalidationState) []activationRevalidationState {
			return activationRevalidationNextStates(arm, state)
		},
		activationRevalidationViolates,
	)
}
