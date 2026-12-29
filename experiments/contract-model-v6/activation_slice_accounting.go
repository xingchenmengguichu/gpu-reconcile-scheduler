package main

const (
	activationSliceCount = 2
	activationPodSlices  = 1
)

type activationSliceAccountingState struct {
	Phase    uint8 // 0 start, 1 card configured, 2 decided
	Known    bool
	Used     int8
	Active   bool
	Rejected bool
}

type sliceConfig struct {
	Known bool
	Used  int8
}

var activationSliceConfigs = []sliceConfig{
	{Known: true, Used: 0},
	{Known: true, Used: 1},
	{Known: true, Used: 2},
	{Known: false, Used: 0},
	{Known: false, Used: 1},
	{Known: true, Used: -1},
	{Known: false, Used: -1},
}

func activationSliceAccountingInitialState() activationSliceAccountingState {
	return activationSliceAccountingState{}
}

func activationSliceAccountingValid(state activationSliceAccountingState) bool {
	return state.Known && state.Used >= 0 &&
		int(state.Used) <= activationSliceCount &&
		activationPodSlices <= activationSliceCount-int(state.Used)
}

func activationSliceAccountingAccepts(arm string, state activationSliceAccountingState) bool {
	known, used := state.Known, state.Used
	switch arm {
	case armContract:
		return activationSliceAccountingValid(state)
	case armAcceptUnknownSlice:
		if !known {
			known = true
			used = 0
		}
		return known && used >= 0 && int(used)+activationPodSlices <= activationSliceCount
	case armAcceptNegativeSlice:
		if used < 0 {
			used = 0
		}
		return known && used >= 0 && int(used)+activationPodSlices <= activationSliceCount
	case armIgnoreSliceShortfall:
		return known && used >= 0
	case armLegacyIgnoreSliceFields:
		return true
	default:
		return false
	}
}

func activationSliceAccountingNextStates(arm string, state activationSliceAccountingState) []activationSliceAccountingState {
	switch state.Phase {
	case 0:
		next := make([]activationSliceAccountingState, 0, len(activationSliceConfigs))
		for _, config := range activationSliceConfigs {
			next = append(next, activationSliceAccountingState{
				Phase: 1, Known: config.Known, Used: config.Used,
			})
		}
		return next
	case 1:
		accept := activationSliceAccountingAccepts(arm, state)
		candidate := state
		candidate.Phase = 2
		candidate.Active = accept
		candidate.Rejected = !accept
		return []activationSliceAccountingState{candidate}
	default:
		return nil
	}
}

func activationSliceAccountingViolates(state activationSliceAccountingState) bool {
	if !state.Active {
		return false
	}
	return !activationSliceAccountingValid(state)
}

func runActivationSliceAccounting(arm string) (searchStats, error) {
	if err := checkArmName(modelActivationSliceAccounting, arm); err != nil {
		return searchStats{}, err
	}
	return explore(
		activationSliceAccountingInitialState(),
		func(state activationSliceAccountingState) []activationSliceAccountingState {
			return activationSliceAccountingNextStates(arm, state)
		},
		activationSliceAccountingViolates,
	)
}
