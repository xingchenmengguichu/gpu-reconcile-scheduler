package main

import "fmt"

const (
	holdEarlierEnd uint8 = 4
	holdBefore     uint8 = 2
	holdDuration   uint8 = 2
	holdMaxStart   uint8 = 8
)

type holdIntervalState struct {
	EarlierEnd uint8
	HoldBefore uint8
	Duration   uint8
	Chosen     bool
	Start      uint8
	Planned    bool
	Rejected   bool
}

func holdIntervalInitialState() holdIntervalState {
	return holdIntervalState{EarlierEnd: holdEarlierEnd, HoldBefore: holdBefore, Duration: holdDuration}
}

func holdIntervalsOverlap(start, earlierEnd, holdBefore, duration uint8) (execOverlap, holdOverlap bool) {
	end := start + duration
	execOverlap = start < earlierEnd && end > 0
	holdStart := uint8(0)
	if start > holdBefore {
		holdStart = start - holdBefore
	}
	holdOverlap = holdStart < earlierEnd && end > 0
	return execOverlap, holdOverlap
}

func holdIntervalAccepts(arm string, execOverlap, holdOverlap bool) bool {
	switch arm {
	case armContract:
		return !execOverlap && !holdOverlap
	case armIgnoreHoldInterval, armLegacyIgnoreHoldInterval:
		return !execOverlap
	default:
		return false
	}
}

func holdIntervalNextStates(arm string, state holdIntervalState) []holdIntervalState {
	if state.Chosen {
		return nil
	}
	next := make([]holdIntervalState, 0, holdMaxStart+1)
	for start := uint8(0); start <= holdMaxStart; start++ {
		execOverlap, holdOverlap := holdIntervalsOverlap(start, state.EarlierEnd, state.HoldBefore, state.Duration)
		accepted := holdIntervalAccepts(arm, execOverlap, holdOverlap)
		candidate := state
		candidate.Chosen = true
		candidate.Start = start
		candidate.Planned = accepted
		candidate.Rejected = !accepted
		next = append(next, candidate)
	}
	return next
}

func holdIntervalViolates(state holdIntervalState) bool {
	if !state.Chosen || !state.Planned {
		return false
	}
	execOverlap, holdOverlap := holdIntervalsOverlap(state.Start, state.EarlierEnd, state.HoldBefore, state.Duration)
	return execOverlap || holdOverlap
}

func runHoldIntervalPlanning(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreHoldInterval, armLegacyIgnoreHoldInterval:
	default:
		return searchStats{}, fmt.Errorf("unknown hold_interval_planning arm %q", arm)
	}
	return explore(
		holdIntervalInitialState(),
		func(state holdIntervalState) []holdIntervalState {
			return holdIntervalNextStates(arm, state)
		},
		holdIntervalViolates,
	)
}
