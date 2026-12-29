package main

import "fmt"

type restoreConflictStage uint8

const (
	restoreConflictInitial restoreConflictStage = iota
	restoreConflictOneLiveLease
	restoreConflictRestored
)

type restoreConflictKind uint8

const (
	restoreConflictNone restoreConflictKind = iota
	restoreConflictAllocation
	restoreConflictClaim
	restoreConflictDevice
	restoreConflictPartition
	restoreConflictKindCount
)

type restoreConflictState struct {
	Stage    restoreConflictStage
	Conflict restoreConflictKind
}

type restoreConflictActionKind uint8

const (
	restoreConflictActionAddFirst restoreConflictActionKind = iota
	restoreConflictActionRestoreSecond
)

type restoreConflictAction struct {
	Kind     restoreConflictActionKind
	Conflict restoreConflictKind
}

func restoreConflictInitialState() restoreConflictState {
	return restoreConflictState{}
}

func enumerateRestoreConflictActions(state restoreConflictState) []restoreConflictAction {
	switch state.Stage {
	case restoreConflictInitial:
		return []restoreConflictAction{{Kind: restoreConflictActionAddFirst}}
	case restoreConflictOneLiveLease:
		actions := make([]restoreConflictAction, 0, restoreConflictKindCount)
		for conflict := restoreConflictKind(0); conflict < restoreConflictKindCount; conflict++ {
			actions = append(actions, restoreConflictAction{
				Kind:     restoreConflictActionRestoreSecond,
				Conflict: conflict,
			})
		}
		return actions
	default:
		return nil
	}
}

func restoreConflictArmIgnores(arm string, conflict restoreConflictKind) bool {
	switch {
	case conflict == restoreConflictAllocation && arm == armIgnoreAllocationConflict:
		return true
	case conflict == restoreConflictClaim && arm == armIgnoreClaimConflict:
		return true
	case conflict == restoreConflictDevice && arm == armIgnoreDeviceConflict:
		return true
	case conflict == restoreConflictPartition && arm == armIgnorePartitionConflict:
		return true
	default:
		return false
	}
}

func applyRestoreConflictAction(arm string, state restoreConflictState, action restoreConflictAction) (restoreConflictState, bool) {
	switch action.Kind {
	case restoreConflictActionAddFirst:
		if state.Stage != restoreConflictInitial {
			return state, false
		}
		state.Stage = restoreConflictOneLiveLease
		return state, true
	case restoreConflictActionRestoreSecond:
		if state.Stage != restoreConflictOneLiveLease || action.Conflict >= restoreConflictKindCount {
			return state, false
		}
		if action.Conflict != restoreConflictNone && !restoreConflictArmIgnores(arm, action.Conflict) {
			return state, false
		}
		state.Stage = restoreConflictRestored
		state.Conflict = action.Conflict
		return state, true
	default:
		return state, false
	}
}

func restoreConflictNextStates(arm string, state restoreConflictState) []restoreConflictState {
	actions := enumerateRestoreConflictActions(state)
	next := make([]restoreConflictState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyRestoreConflictAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func restoreConflictViolates(state restoreConflictState) bool {
	return state.Stage == restoreConflictRestored && state.Conflict != restoreConflictNone
}

func runRestoreConflict(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreAllocationConflict, armIgnoreClaimConflict,
		armIgnoreDeviceConflict, armIgnorePartitionConflict:
	default:
		return searchStats{}, fmt.Errorf("unknown restore_conflict arm %q", arm)
	}
	return explore(
		restoreConflictInitialState(),
		func(state restoreConflictState) []restoreConflictState { return restoreConflictNextStates(arm, state) },
		restoreConflictViolates,
	)
}
