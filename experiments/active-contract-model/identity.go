package main

import "fmt"

const (
	identitySlotCount         = 2
	identityCardCapacityUnits = 2
)

type identityPhase uint8

const (
	identityPhaseEmpty identityPhase = iota
	identityPhasePending
	identityPhaseActive
	identityPhaseTerminal
)

type identityTuple struct {
	PodUID   int8
	ClaimUID int8
	DeviceID int8
}

var identityTuples = []identityTuple{
	{PodUID: 1, ClaimUID: 1, DeviceID: 1},
	{PodUID: 2, ClaimUID: 2, DeviceID: 2},
}

type identitySlot struct {
	Phase    identityPhase
	Identity identityTuple
}

type identityState struct {
	Slots        [identitySlotCount]identitySlot
	Durable      [identitySlotCount]identitySlot
	SnapshotFree int8
	Crashed      bool
}

type identityActionKind uint8

const (
	identityActionReserve identityActionKind = iota
	identityActionActivate
	identityActionFinish
	identityActionPersist
	identityActionSnapshotUpdate
	identityActionCrash
	identityActionRestore
	identityActionReplay
)

type identityAction struct {
	Kind          identityActionKind
	Slot          int
	Identity      identityTuple
	RequestedFree int8
}

func identityInitialState() identityState {
	return identityState{SnapshotFree: identityCardCapacityUnits}
}

func identityIsLive(phase identityPhase) bool {
	return phase == identityPhasePending || phase == identityPhaseActive
}

func identityValidTuple(identity identityTuple) bool {
	for _, candidate := range identityTuples {
		if identity == candidate {
			return true
		}
	}
	return false
}

func identityLiveCommit(slots [identitySlotCount]identitySlot) int {
	count := 0
	for _, slot := range slots {
		if identityIsLive(slot.Phase) {
			count++
		}
	}
	return count
}

func identityClampSnapshot(state *identityState) {
	available := int8(identityCardCapacityUnits - identityLiveCommit(state.Slots))
	if available < 0 {
		available = 0
	}
	if state.SnapshotFree > available {
		state.SnapshotFree = available
	}
}

func identityLiveIdentityUsed(slots [identitySlotCount]identitySlot, slotIndex int, identity identityTuple) bool {
	for index, slot := range slots {
		if index == slotIndex {
			continue
		}
		if identityIsLive(slot.Phase) && slot.Identity == identity {
			return true
		}
	}
	return false
}

func enumerateIdentityActions(state identityState) []identityAction {
	if state.Crashed {
		return []identityAction{{Kind: identityActionRestore}}
	}
	actions := make([]identityAction, 0, 20)
	for slotIndex := 0; slotIndex < identitySlotCount; slotIndex++ {
		slot := state.Slots[slotIndex]
		switch slot.Phase {
		case identityPhaseEmpty:
			for _, identity := range identityTuples {
				actions = append(actions, identityAction{Kind: identityActionReserve, Slot: slotIndex, Identity: identity})
			}
		case identityPhasePending:
			actions = append(actions, identityAction{Kind: identityActionActivate, Slot: slotIndex})
			actions = append(actions, identityAction{Kind: identityActionFinish, Slot: slotIndex})
			for _, identity := range identityTuples {
				actions = append(actions, identityAction{Kind: identityActionReplay, Slot: slotIndex, Identity: identity})
			}
		case identityPhaseActive:
			actions = append(actions, identityAction{Kind: identityActionFinish, Slot: slotIndex})
			for _, identity := range identityTuples {
				actions = append(actions, identityAction{Kind: identityActionReplay, Slot: slotIndex, Identity: identity})
			}
		case identityPhaseTerminal:
		}
	}
	if state.Durable != state.Slots {
		actions = append(actions, identityAction{Kind: identityActionPersist})
	}
	for requested := int8(0); requested <= identityCardCapacityUnits; requested++ {
		actions = append(actions, identityAction{Kind: identityActionSnapshotUpdate, RequestedFree: requested})
	}
	actions = append(actions, identityAction{Kind: identityActionCrash})
	return actions
}

func applyIdentityAction(arm string, state identityState, action identityAction) (identityState, bool, violationDelta) {
	switch action.Kind {
	case identityActionReserve:
		if state.Crashed || action.Slot < 0 || action.Slot >= identitySlotCount ||
			state.Slots[action.Slot].Phase != identityPhaseEmpty || !identityValidTuple(action.Identity) {
			return state, false, violationDelta{}
		}
		duplicate := identityLiveIdentityUsed(state.Slots, action.Slot, action.Identity)
		if duplicate && arm != armIdentityDuplicateLive {
			return state, false, violationDelta{}
		}
		state.Slots[action.Slot] = identitySlot{Phase: identityPhasePending, Identity: action.Identity}
		identityClampSnapshot(&state)
		delta := violationDelta{}
		if duplicate {
			delta[counterIdentityDuplicateLive]++
			delta[counterIdentityViolation]++
		}
		return state, true, delta
	case identityActionActivate:
		if state.Crashed || action.Slot < 0 || action.Slot >= identitySlotCount ||
			state.Slots[action.Slot].Phase != identityPhasePending {
			return state, false, violationDelta{}
		}
		state.Slots[action.Slot].Phase = identityPhaseActive
		return state, true, violationDelta{}
	case identityActionFinish:
		if state.Crashed || action.Slot < 0 || action.Slot >= identitySlotCount ||
			!identityIsLive(state.Slots[action.Slot].Phase) {
			return state, false, violationDelta{}
		}
		state.Slots[action.Slot].Phase = identityPhaseTerminal
		identityClampSnapshot(&state)
		return state, true, violationDelta{}
	case identityActionPersist:
		if state.Crashed || state.Durable == state.Slots {
			return state, false, violationDelta{}
		}
		state.Durable = state.Slots
		return state, true, violationDelta{}
	case identityActionSnapshotUpdate:
		if state.Crashed || action.RequestedFree < 0 || action.RequestedFree > identityCardCapacityUnits {
			return state, false, violationDelta{}
		}
		available := int8(identityCardCapacityUnits - identityLiveCommit(state.Slots))
		previous := state.SnapshotFree
		delta := violationDelta{}
		if arm == armIdentitySnapshotFreeLive {
			if action.RequestedFree > available {
				delta[counterIdentitySnapshotFreeLive]++
				delta[counterIdentityViolation]++
			}
			state.SnapshotFree = action.RequestedFree
		} else {
			state.SnapshotFree = action.RequestedFree
			if state.SnapshotFree > available {
				state.SnapshotFree = available
			}
		}
		if state.SnapshotFree == previous && len(delta) == 0 {
			return state, false, violationDelta{}
		}
		return state, true, delta
	case identityActionCrash:
		if state.Crashed {
			return state, false, violationDelta{}
		}
		state.Crashed = true
		return state, true, violationDelta{}
	case identityActionRestore:
		if !state.Crashed {
			return state, false, violationDelta{}
		}
		restored := state.Durable
		delta := violationDelta{}
		if arm == armIdentityTerminalResurrect {
			resurrected := false
			for slotIndex := range restored {
				if restored[slotIndex].Phase == identityPhaseTerminal {
					restored[slotIndex].Phase = identityPhaseActive
					resurrected = true
				}
			}
			if resurrected {
				delta[counterIdentityTerminalResurrect]++
				delta[counterIdentityViolation]++
			}
		}
		state.Slots = restored
		state.Crashed = false
		identityClampSnapshot(&state)
		return state, true, delta
	case identityActionReplay:
		if state.Crashed || action.Slot < 0 || action.Slot >= identitySlotCount ||
			!identityIsLive(state.Slots[action.Slot].Phase) || !identityValidTuple(action.Identity) {
			return state, false, violationDelta{}
		}
		current := state.Slots[action.Slot].Identity
		if action.Identity == current {
			return state, true, violationDelta{}
		}
		if identityLiveIdentityUsed(state.Slots, action.Slot, action.Identity) {
			return state, false, violationDelta{}
		}
		if arm != armIdentityReinterpretation {
			return state, false, violationDelta{}
		}
		state.Slots[action.Slot].Identity = action.Identity
		return state, true, violationDelta{
			counterIdentityReinterpretation: 1,
			counterIdentityViolation:        1,
		}
	default:
		return state, false, violationDelta{}
	}
}

func runIdentityArm(arm string, limits searchLimits, result *Result) error {
	switch arm {
	case armContract, armIdentityReinterpretation, armIdentityTerminalResurrect,
		armIdentitySnapshotFreeLive, armIdentityDuplicateLive:
	default:
		return fmt.Errorf("unknown %s arm %q", modelIdentityRecovery, arm)
	}
	start := identityInitialState()
	return explore(
		start,
		enumerateIdentityActions,
		func(state identityState, action identityAction) (identityState, bool, violationDelta) {
			return applyIdentityAction(arm, state, action)
		},
		limits,
		result,
	)
}
