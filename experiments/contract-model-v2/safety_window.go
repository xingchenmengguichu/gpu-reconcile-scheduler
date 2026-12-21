package main

import "fmt"

const (
	windowNowMinimum    int8 = 1
	windowNowMaximum    int8 = 3
	windowHorizonTick   int8 = 5
	windowSlotCount          = 2
	windowHoldSpanTicks int8 = 2
)

type windowSlotPhase uint8

const (
	windowSlotEmpty windowSlotPhase = iota
	windowSlotPending
	windowSlotActive
	windowSlotTerminal
)

type WindowSlot struct {
	Phase          windowSlotPhase
	StartTick      int8
	EndTick        int8
	HardEnd        bool
	PodGone        bool
	DeviceReleased bool
}

type WindowState struct {
	Now   int8
	Slots [windowSlotCount]WindowSlot
}

type windowActionKind uint8

const (
	windowActionHold windowActionKind = iota
	windowActionActivate
	windowActionObservePodGone
	windowActionObserveDeviceReleased
	windowActionCompleteLease
	windowActionAdvanceClock
)

type windowAction struct {
	Kind    windowActionKind
	Pod     int
	HardEnd bool
}

func windowInitialState() WindowState {
	return WindowState{Now: windowNowMinimum}
}

func enumerateWindowActions(state WindowState) []windowAction {
	actions := make([]windowAction, 0, 12)
	for pod := 0; pod < windowSlotCount; pod++ {
		slot := state.Slots[pod]
		switch slot.Phase {
		case windowSlotEmpty:
			actions = append(actions, windowAction{Kind: windowActionHold, Pod: pod})
		case windowSlotPending:
			if state.Now >= slot.StartTick+1 && state.Now < slot.EndTick {
				actions = append(actions,
					windowAction{Kind: windowActionActivate, Pod: pod, HardEnd: false},
					windowAction{Kind: windowActionActivate, Pod: pod, HardEnd: true},
				)
			}
		case windowSlotActive:
			if !slot.PodGone {
				actions = append(actions, windowAction{Kind: windowActionObservePodGone, Pod: pod})
			}
			if !slot.DeviceReleased {
				actions = append(actions, windowAction{Kind: windowActionObserveDeviceReleased, Pod: pod})
			}
			if slot.PodGone && slot.DeviceReleased {
				actions = append(actions, windowAction{Kind: windowActionCompleteLease, Pod: pod})
			}
		}
	}
	if state.Now < windowNowMaximum {
		actions = append(actions, windowAction{Kind: windowActionAdvanceClock})
	}
	return actions
}

func windowStrictOccupied(slot WindowSlot, now, tick int8) bool {
	switch slot.Phase {
	case windowSlotPending:
		if now >= slot.EndTick {
			return tick >= slot.StartTick
		}
		return tick >= slot.StartTick && tick < slot.EndTick
	case windowSlotActive:
		if slot.HardEnd && slot.PodGone && slot.DeviceReleased {
			return tick >= slot.StartTick && tick < slot.EndTick
		}
		return tick >= slot.StartTick
	default:
		return false
	}
}

func windowProjectedOccupied(slot WindowSlot, now, tick int8, arm string) bool {
	switch slot.Phase {
	case windowSlotPending:
		if arm == armIgnoreHold {
			executionStart := slot.EndTick - 1
			return tick >= executionStart && tick < slot.EndTick
		}
		return windowStrictOccupied(slot, now, tick)
	case windowSlotActive:
		start, end := slot.StartTick, slot.EndTick
		inBounded := tick >= start && tick < end
		if slot.HardEnd && slot.PodGone && slot.DeviceReleased {
			return inBounded
		}
		if arm == armIgnoreHardEndEvidence && slot.HardEnd {
			return inBounded
		}
		if arm == armFreeAtPlannedEnd {
			return inBounded
		}
		return windowStrictOccupied(slot, now, tick)
	default:
		return false
	}
}

func windowExceeds(slots [windowSlotCount]WindowSlot, now int8, arm string, projected bool) bool {
	for tick := int8(1); tick <= windowHorizonTick; tick++ {
		occupied := 0
		for slotIndex := 0; slotIndex < windowSlotCount; slotIndex++ {
			slot := slots[slotIndex]
			if projected {
				if windowProjectedOccupied(slot, now, tick, arm) {
					occupied++
				}
			} else if windowStrictOccupied(slot, now, tick) {
				occupied++
			}
		}
		if occupied > 1 {
			return true
		}
	}
	return false
}

func windowNewStrictViolation(before, after WindowState) bool {
	return !windowExceeds(before.Slots, before.Now, armContract, false) &&
		windowExceeds(after.Slots, after.Now, armContract, false)
}

func applyWindowAction(arm string, state WindowState, action windowAction) (WindowState, bool, violationDelta) {
	switch action.Kind {
	case windowActionHold:
		slot := state.Slots[action.Pod]
		if slot.Phase != windowSlotEmpty {
			return state, false, violationDelta{}
		}
		next := state
		next.Slots[action.Pod] = WindowSlot{
			Phase:     windowSlotPending,
			StartTick: state.Now,
			EndTick:   state.Now + windowHoldSpanTicks,
		}
		if windowExceeds(next.Slots, next.Now, arm, true) {
			return state, false, violationDelta{}
		}
		delta := violationDelta{}
		if !windowExceeds(state.Slots, state.Now, armContract, false) &&
			windowExceeds(next.Slots, next.Now, armContract, false) {
			delta.c5WindowViolation = 1
		}
		return next, true, delta
	case windowActionActivate:
		slot := state.Slots[action.Pod]
		if slot.Phase != windowSlotPending || state.Now < slot.StartTick+1 || state.Now >= slot.EndTick {
			return state, false, violationDelta{}
		}
		next := state
		slot.Phase = windowSlotActive
		slot.StartTick = state.Now
		slot.HardEnd = action.HardEnd
		slot.PodGone = false
		slot.DeviceReleased = false
		next.Slots[action.Pod] = slot
		if arm == armContract && windowExceeds(next.Slots, next.Now, armContract, false) {
			return state, false, violationDelta{}
		}
		delta := violationDelta{}
		if windowNewStrictViolation(state, next) {
			delta.c5WindowViolation = 1
		}
		return next, true, delta
	case windowActionObservePodGone:
		slot := state.Slots[action.Pod]
		if slot.Phase != windowSlotActive || slot.PodGone {
			return state, false, violationDelta{}
		}
		next := state
		slot.PodGone = true
		next.Slots[action.Pod] = slot
		return next, true, violationDelta{}
	case windowActionObserveDeviceReleased:
		slot := state.Slots[action.Pod]
		if slot.Phase != windowSlotActive || slot.DeviceReleased {
			return state, false, violationDelta{}
		}
		next := state
		slot.DeviceReleased = true
		next.Slots[action.Pod] = slot
		return next, true, violationDelta{}
	case windowActionCompleteLease:
		slot := state.Slots[action.Pod]
		if slot.Phase != windowSlotActive || !slot.PodGone || !slot.DeviceReleased {
			return state, false, violationDelta{}
		}
		next := state
		next.Slots[action.Pod] = WindowSlot{Phase: windowSlotTerminal}
		return next, true, violationDelta{}
	case windowActionAdvanceClock:
		if state.Now >= windowNowMaximum {
			return state, false, violationDelta{}
		}
		next := state
		next.Now++
		delta := violationDelta{}
		if windowNewStrictViolation(state, next) {
			delta.c5WindowViolation = 1
		}
		return next, true, delta
	default:
		return state, false, violationDelta{}
	}
}

func runWindowArm(arm string, result *Result) error {
	switch arm {
	case armContract, armIgnoreHold, armFreeAtPlannedEnd, armIgnoreHardEndEvidence:
	default:
		return fmt.Errorf("unknown safety_window arm %q", arm)
	}
	start := windowInitialState()
	return explore(
		start,
		enumerateWindowActions,
		func(state WindowState, action windowAction) (WindowState, bool, violationDelta) {
			return applyWindowAction(arm, state, action)
		},
		nil,
		result,
	)
}
