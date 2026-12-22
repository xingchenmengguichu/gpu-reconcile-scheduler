package main

import "fmt"

const (
	strictConfigDisabledBit   uint8 = 1 << 0
	strictConfigActivationBit uint8 = 1 << 1
	strictConfigFreshnessBit  uint8 = 1 << 2
	strictConfigSliceBit      uint8 = 1 << 3
	strictConfigMaskCount     uint8 = 1 << 4
)

type strictConfigState struct {
	Stage uint8
	Mask  uint8
}

const (
	strictConfigStageInitial uint8 = iota
	strictConfigStageSelected
	strictConfigStageAccepted
)

type strictConfigActionKind uint8

const (
	strictConfigActionSelect strictConfigActionKind = iota
	strictConfigActionValidate
)

type strictConfigAction struct {
	Kind strictConfigActionKind
	Mask uint8
}

func strictConfigInitialState() strictConfigState {
	return strictConfigState{}
}

func enumerateStrictConfigActions(state strictConfigState) []strictConfigAction {
	actions := make([]strictConfigAction, 0, strictConfigMaskCount)
	switch state.Stage {
	case strictConfigStageInitial:
		for mask := uint8(0); mask < strictConfigMaskCount; mask++ {
			actions = append(actions, strictConfigAction{Kind: strictConfigActionSelect, Mask: mask})
		}
	case strictConfigStageSelected:
		actions = append(actions, strictConfigAction{Kind: strictConfigActionValidate})
	}
	return actions
}

func strictConfigContractValid(mask uint8) bool {
	if mask&strictConfigDisabledBit == 0 {
		return true
	}
	return mask&(strictConfigActivationBit|strictConfigFreshnessBit|strictConfigSliceBit) == 0
}

func strictConfigAdmits(arm string, mask uint8) bool {
	if mask&strictConfigDisabledBit == 0 {
		return true
	}
	strictActivation := mask&strictConfigActivationBit != 0
	strictFreshness := mask&strictConfigFreshnessBit != 0
	strictSlice := mask&strictConfigSliceBit != 0
	switch arm {
	case armContract:
		return !strictActivation && !strictFreshness && !strictSlice
	case armAllowDisabledStrictActivation:
		return !strictFreshness && !strictSlice
	case armAllowDisabledStrictFreshness:
		return !strictActivation && !strictSlice
	case armAllowDisabledStrictSlice:
		return !strictActivation && !strictFreshness
	default:
		return false
	}
}

func applyStrictConfigAction(arm string, state strictConfigState, action strictConfigAction) (strictConfigState, bool) {
	switch action.Kind {
	case strictConfigActionSelect:
		if state.Stage != strictConfigStageInitial || action.Mask >= strictConfigMaskCount {
			return state, false
		}
		state.Stage = strictConfigStageSelected
		state.Mask = action.Mask
		return state, true
	case strictConfigActionValidate:
		if state.Stage != strictConfigStageSelected {
			return state, false
		}
		if !strictConfigAdmits(arm, state.Mask) {
			return state, false
		}
		state.Stage = strictConfigStageAccepted
		return state, true
	default:
		return state, false
	}
}

func strictConfigNextStates(arm string, state strictConfigState) []strictConfigState {
	actions := enumerateStrictConfigActions(state)
	next := make([]strictConfigState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyStrictConfigAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func strictConfigViolates(state strictConfigState) bool {
	return state.Stage == strictConfigStageAccepted && !strictConfigContractValid(state.Mask)
}

func runStrictConfig(arm string) (searchStats, error) {
	switch arm {
	case armContract, armAllowDisabledStrictActivation, armAllowDisabledStrictFreshness, armAllowDisabledStrictSlice:
	default:
		return searchStats{}, fmt.Errorf("unknown strict_config arm %q", arm)
	}
	return explore(
		strictConfigInitialState(),
		func(state strictConfigState) []strictConfigState { return strictConfigNextStates(arm, state) },
		strictConfigViolates,
	)
}
