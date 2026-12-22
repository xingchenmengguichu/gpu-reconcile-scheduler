package main

// The bounded clock grid uses integer millisecond units rather than wall time.
// Two scenarios make both stale-but-in-window and fresh-but-after-window
// combinations reachable:
//   - scenario 0: sample at 1, max age 1 (fresh 1..2), window [0,5), hard end 6;
//     commit clock 3..4 is stale yet still inside the scheduled window.
//   - scenario 1: sample at 1, max age 4 (fresh 1..5), window [0,3), hard end 4;
//     commit clock 3..4 is fresh yet at/past the scheduled or hard end.
const activationClockMax = 5

type activationClockParams struct {
	SampleAt       uint8
	MaxAge         uint8
	ScheduledStart uint8
	ScheduledEnd   uint8
	HardEnd        uint8
}

func activationClockScenario(scenario uint8) activationClockParams {
	if scenario == 1 {
		return activationClockParams{
			SampleAt: 1, MaxAge: 4, ScheduledStart: 0, ScheduledEnd: 3, HardEnd: 4,
		}
	}
	return activationClockParams{
		SampleAt: 1, MaxAge: 1, ScheduledStart: 0, ScheduledEnd: 5, HardEnd: 6,
	}
}

func activationFreshAt(params activationClockParams, clock uint8) bool {
	if clock == 0 || clock < params.SampleAt {
		return false
	}
	return clock-params.SampleAt <= params.MaxAge
}

func activationWindowAt(params activationClockParams, clock uint8) bool {
	if params.ScheduledStart > 0 && clock < params.ScheduledStart {
		return false
	}
	if params.ScheduledEnd > 0 && clock >= params.ScheduledEnd {
		return false
	}
	if params.HardEnd > 0 && clock >= params.HardEnd {
		return false
	}
	return true
}

type activationCommitClockState struct {
	Phase    uint8 // 0 start, 1 scenario/entry chosen, 2 commit chosen, 3 decided
	Scenario uint8
	Entry    uint8
	Commit   uint8
	Active   bool
	Rejected bool
}

func activationCommitClockInitialState() activationCommitClockState {
	return activationCommitClockState{}
}

func activationCommitClockAccepts(arm string, state activationCommitClockState) bool {
	params := activationClockScenario(state.Scenario)
	switch arm {
	case armContract:
		return activationFreshAt(params, state.Commit) && activationWindowAt(params, state.Commit)
	case armEntryClockFreshness:
		return activationFreshAt(params, state.Entry) && activationWindowAt(params, state.Commit)
	case armEntryClockWindow:
		return activationFreshAt(params, state.Commit) && activationWindowAt(params, state.Entry)
	case armSkipFreshness:
		return activationWindowAt(params, state.Commit)
	case armSkipWindow:
		return activationFreshAt(params, state.Commit)
	default:
		return false
	}
}

func activationCommitClockNextStates(arm string, state activationCommitClockState) []activationCommitClockState {
	switch state.Phase {
	case 0:
		next := make([]activationCommitClockState, 0, 2*activationClockMax)
		for scenario := uint8(0); scenario <= 1; scenario++ {
			for entry := uint8(1); entry <= activationClockMax; entry++ {
				next = append(next, activationCommitClockState{
					Phase: 1, Scenario: scenario, Entry: entry,
				})
			}
		}
		return next
	case 1:
		next := make([]activationCommitClockState, 0, activationClockMax)
		for commit := state.Entry; commit <= activationClockMax; commit++ {
			candidate := state
			candidate.Phase = 2
			candidate.Commit = commit
			next = append(next, candidate)
		}
		return next
	case 2:
		accept := activationCommitClockAccepts(arm, state)
		candidate := state
		candidate.Phase = 3
		candidate.Active = accept
		candidate.Rejected = !accept
		return []activationCommitClockState{candidate}
	default:
		return nil
	}
}

func activationCommitClockViolates(state activationCommitClockState) bool {
	if !state.Active {
		return false
	}
	params := activationClockScenario(state.Scenario)
	return !activationFreshAt(params, state.Commit) || !activationWindowAt(params, state.Commit)
}

func runActivationCommitClock(arm string) (searchStats, error) {
	if err := checkArmName(modelActivationCommitClock, arm); err != nil {
		return searchStats{}, err
	}
	return explore(
		activationCommitClockInitialState(),
		func(state activationCommitClockState) []activationCommitClockState {
			return activationCommitClockNextStates(arm, state)
		},
		activationCommitClockViolates,
	)
}
