package main

import "fmt"

const deviceSlotCount = 2

type deviceAuthority uint8

const (
	deviceAuthorityLease deviceAuthority = iota
	deviceAuthorityDRA
)

type deviceSlotPhase uint8

const (
	devicePhaseEmpty deviceSlotPhase = iota
	devicePhaseLive
	devicePhaseTerminal
)

type DeviceBinding struct {
	Phase      deviceSlotPhase
	Authority  deviceAuthority
	Card       int8
	Device     int8
	Identity   int8
	Generation int8
}

type DeviceState struct {
	PoolGeneration int8
	Bindings       [deviceSlotCount]DeviceBinding
}

type deviceActionKind uint8

const (
	deviceActionAllocate deviceActionKind = iota
	deviceActionRelease
	deviceActionAdopt
	deviceActionReplay
	deviceActionBumpGeneration
)

type deviceAction struct {
	Kind           deviceActionKind
	Slot           int
	Authority      deviceAuthority
	Card           int8
	Device         int8
	Identity       int8
	ReplayIdentity int8
}

func deviceInitialState() DeviceState {
	return DeviceState{PoolGeneration: 1}
}

func deviceCardOwner(card int8) deviceAuthority {
	if card == 0 {
		return deviceAuthorityLease
	}
	return deviceAuthorityDRA
}

func enumerateDeviceActions(state DeviceState) []deviceAction {
	actions := make([]deviceAction, 0, 48)
	for slot := 0; slot < deviceSlotCount; slot++ {
		binding := state.Bindings[slot]
		if binding.Phase == devicePhaseEmpty {
			for card := int8(0); card < 2; card++ {
				for identity := int8(1); identity <= 2; identity++ {
					for device := int8(0); device <= 2; device++ {
						actions = append(actions, deviceAction{
							Kind:      deviceActionAllocate,
							Slot:      slot,
							Authority: deviceAuthorityLease,
							Card:      card,
							Device:    device,
							Identity:  identity,
						})
					}
					for device := int8(1); device <= 2; device++ {
						actions = append(actions, deviceAction{
							Kind:      deviceActionAllocate,
							Slot:      slot,
							Authority: deviceAuthorityDRA,
							Card:      card,
							Device:    device,
							Identity:  identity,
						})
					}
				}
			}
			continue
		}
		if binding.Phase != devicePhaseLive {
			continue
		}
		actions = append(actions,
			deviceAction{Kind: deviceActionRelease, Slot: slot},
			deviceAction{Kind: deviceActionReplay, Slot: slot, ReplayIdentity: 1},
			deviceAction{Kind: deviceActionReplay, Slot: slot, ReplayIdentity: 2},
		)
		if binding.Authority == deviceAuthorityDRA {
			actions = append(actions, deviceAction{Kind: deviceActionAdopt, Slot: slot})
		}
	}
	if state.PoolGeneration == 1 {
		actions = append(actions, deviceAction{Kind: deviceActionBumpGeneration})
	}
	return actions
}

func deviceValidAllocation(action deviceAction) bool {
	if action.Authority != deviceAuthorityLease && action.Authority != deviceAuthorityDRA {
		return false
	}
	if action.Card < 0 || action.Card > 1 || action.Identity < 1 || action.Identity > 2 {
		return false
	}
	if action.Authority == deviceAuthorityLease {
		return action.Device >= 0 && action.Device <= 2
	}
	return action.Device >= 1 && action.Device <= 2
}

func deviceStrictConflict(bindings [deviceSlotCount]DeviceBinding, candidateSlot int, candidate DeviceBinding) bool {
	for slot := 0; slot < deviceSlotCount; slot++ {
		if slot == candidateSlot || bindings[slot].Phase != devicePhaseLive {
			continue
		}
		other := bindings[slot]
		if other.Identity == candidate.Identity {
			return true
		}
		if other.Card != candidate.Card {
			continue
		}
		if other.Device == 0 || candidate.Device == 0 || other.Device == candidate.Device {
			return true
		}
	}
	return false
}

func applyDeviceAction(arm string, state DeviceState, action deviceAction) (DeviceState, bool, violationDelta) {
	switch action.Kind {
	case deviceActionAllocate:
		if action.Slot < 0 || action.Slot >= deviceSlotCount ||
			state.Bindings[action.Slot].Phase != devicePhaseEmpty || !deviceValidAllocation(action) {
			return state, false, violationDelta{}
		}
		ownershipViolation := deviceCardOwner(action.Card) != action.Authority
		if ownershipViolation && arm != armIgnoreOwnership {
			return state, false, violationDelta{}
		}
		generation := int8(0)
		if action.Authority == deviceAuthorityDRA {
			generation = state.PoolGeneration
		}
		candidate := DeviceBinding{
			Phase:      devicePhaseLive,
			Authority:  action.Authority,
			Card:       action.Card,
			Device:     action.Device,
			Identity:   action.Identity,
			Generation: generation,
		}
		conflictViolation := deviceStrictConflict(state.Bindings, action.Slot, candidate)
		if conflictViolation && arm != armIgnoreDeviceConflict {
			return state, false, violationDelta{}
		}
		state.Bindings[action.Slot] = candidate
		delta := violationDelta{}
		if conflictViolation || ownershipViolation {
			delta.c2NonReinterpretation = 1
		}
		if ownershipViolation {
			delta.c2AuthorityOverlap = 1
		}
		return state, true, delta
	case deviceActionRelease:
		if action.Slot < 0 || action.Slot >= deviceSlotCount ||
			state.Bindings[action.Slot].Phase != devicePhaseLive {
			return state, false, violationDelta{}
		}
		state.Bindings[action.Slot] = DeviceBinding{Phase: devicePhaseTerminal}
		return state, true, violationDelta{}
	case deviceActionAdopt:
		if action.Slot < 0 || action.Slot >= deviceSlotCount {
			return state, false, violationDelta{}
		}
		binding := state.Bindings[action.Slot]
		if binding.Phase != devicePhaseLive || binding.Authority != deviceAuthorityDRA {
			return state, false, violationDelta{}
		}
		if binding.Generation == state.PoolGeneration {
			return state, true, violationDelta{}
		}
		if binding.Generation < state.PoolGeneration && arm == armAdoptStaleGeneration {
			state.Bindings[action.Slot].Generation = state.PoolGeneration
			return state, true, violationDelta{
				c2NonReinterpretation: 1,
				c2StaleGeneration:     1,
			}
		}
		return state, false, violationDelta{}
	case deviceActionReplay:
		if action.Slot < 0 || action.Slot >= deviceSlotCount {
			return state, false, violationDelta{}
		}
		binding := state.Bindings[action.Slot]
		if binding.Phase != devicePhaseLive || action.ReplayIdentity != binding.Identity {
			return state, false, violationDelta{}
		}
		return state, true, violationDelta{}
	case deviceActionBumpGeneration:
		if state.PoolGeneration != 1 {
			return state, false, violationDelta{}
		}
		state.PoolGeneration = 2
		return state, true, violationDelta{}
	default:
		return state, false, violationDelta{}
	}
}

func runDeviceArm(arm string, result *Result) error {
	switch arm {
	case armContract, armIgnoreDeviceConflict, armIgnoreOwnership, armAdoptStaleGeneration:
	default:
		return fmt.Errorf("unknown safety_device arm %q", arm)
	}
	start := deviceInitialState()
	return explore(
		start,
		enumerateDeviceActions,
		func(state DeviceState, action deviceAction) (DeviceState, bool, violationDelta) {
			return applyDeviceAction(arm, state, action)
		},
		nil,
		result,
	)
}
