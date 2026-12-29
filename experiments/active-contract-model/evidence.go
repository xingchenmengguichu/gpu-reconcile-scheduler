package main

import "fmt"

const (
	evidenceClockMinimum int8 = 1
	evidenceClockMaximum int8 = 3
	evidenceBoundPodUID  int8 = 1
	evidenceDeviceFirst  int8 = 1
	evidenceDeviceSecond int8 = 2
)

type evidencePhase uint8

const (
	evidencePhaseEmpty evidencePhase = iota
	evidencePhasePending
	evidencePhaseActive
	evidencePhaseReleased
	evidencePhaseExpired
	evidencePhaseFailed
)

type evidenceLease struct {
	Phase        evidencePhase
	PodUID       int8
	PodBoundAt   int8
	DeviceID     int8
	ActivationAt int8
}

type evidenceRecord struct {
	Present            bool
	PodGone            bool
	DeviceReleased     bool
	TargetPodUID       int8
	TargetDeviceID     int8
	ObservedAt         int8
	RecordedAt         int8
	ObserverAuthorized bool
}

type evidenceState struct {
	Now              int8
	Lease            evidenceLease
	Durable          evidenceLease
	Evidence         evidenceRecord
	Crashed          bool
	CapacityReturned bool
}

type evidenceActionKind uint8

const (
	evidenceActionCreatePending evidenceActionKind = iota
	evidenceActionBindPod
	evidenceActionActivate
	evidenceActionAdvanceClock
	evidenceActionObserveEvidence
	evidenceActionTerminalize
	evidenceActionTimerReclaim
	evidenceActionReturnCapacity
	evidenceActionPersist
	evidenceActionCrash
	evidenceActionRestore
)

type evidenceAction struct {
	Kind     evidenceActionKind
	DeviceID int8
	Evidence evidenceRecord
	Target   evidencePhase
}

func evidenceInitialState() evidenceState {
	return evidenceState{Now: evidenceClockMinimum}
}

func evidenceIsLive(phase evidencePhase) bool {
	return phase == evidencePhasePending || phase == evidencePhaseActive
}

func evidenceIsTerminal(phase evidencePhase) bool {
	return phase == evidencePhaseReleased || phase == evidencePhaseExpired || phase == evidencePhaseFailed
}

func evidenceLowerBound(lease evidenceLease) int8 {
	if lease.Phase == evidencePhaseActive {
		lower := lease.ActivationAt
		if lease.PodBoundAt > lower {
			lower = lease.PodBoundAt
		}
		return lower
	}
	if lease.PodUID != 0 {
		return lease.PodBoundAt
	}
	return 0
}

func evidenceTerminalLease(lease evidenceLease, target evidencePhase) evidenceLease {
	return evidenceLease{
		Phase:    target,
		PodUID:   lease.PodUID,
		DeviceID: lease.DeviceID,
	}
}

func evidenceCandidates(lease evidenceLease, now int8) []evidenceRecord {
	lower := evidenceLowerBound(lease)
	alternatePodUID := int8(1)
	if lease.PodUID == 1 {
		alternatePodUID = 2
	}
	alternateDeviceID := evidenceDeviceFirst
	if lease.DeviceID == evidenceDeviceFirst {
		alternateDeviceID = evidenceDeviceSecond
	}
	beforeBinding := int8(0)
	if lower > 0 {
		beforeBinding = lower - 1
	}
	matching := evidenceRecord{
		Present:            true,
		PodGone:            true,
		DeviceReleased:     true,
		TargetPodUID:       lease.PodUID,
		TargetDeviceID:     lease.DeviceID,
		ObservedAt:         now,
		RecordedAt:         now,
		ObserverAuthorized: true,
	}
	candidates := []evidenceRecord{
		matching,
		{
			Present:            true,
			PodGone:            true,
			DeviceReleased:     false,
			TargetPodUID:       lease.PodUID,
			TargetDeviceID:     lease.DeviceID,
			ObservedAt:         now,
			RecordedAt:         now,
			ObserverAuthorized: true,
		},
		{
			Present:            true,
			PodGone:            true,
			DeviceReleased:     true,
			TargetPodUID:       alternatePodUID,
			TargetDeviceID:     lease.DeviceID,
			ObservedAt:         now,
			RecordedAt:         now,
			ObserverAuthorized: true,
		},
		{
			Present:            true,
			PodGone:            true,
			DeviceReleased:     true,
			TargetPodUID:       lease.PodUID,
			TargetDeviceID:     alternateDeviceID,
			ObservedAt:         now,
			RecordedAt:         now,
			ObserverAuthorized: true,
		},
		{
			Present:            true,
			PodGone:            true,
			DeviceReleased:     true,
			TargetPodUID:       lease.PodUID,
			TargetDeviceID:     lease.DeviceID,
			ObservedAt:         now,
			RecordedAt:         now,
			ObserverAuthorized: false,
		},
		{
			Present:            true,
			PodGone:            true,
			DeviceReleased:     true,
			TargetPodUID:       lease.PodUID,
			TargetDeviceID:     lease.DeviceID,
			ObservedAt:         beforeBinding,
			RecordedAt:         now,
			ObserverAuthorized: true,
		},
		{
			Present:            true,
			PodGone:            true,
			DeviceReleased:     true,
			TargetPodUID:       lease.PodUID,
			TargetDeviceID:     lease.DeviceID,
			ObservedAt:         now + 1,
			RecordedAt:         now,
			ObserverAuthorized: true,
		},
		{
			Present:            true,
			PodGone:            true,
			DeviceReleased:     true,
			TargetPodUID:       lease.PodUID,
			TargetDeviceID:     lease.DeviceID,
			ObservedAt:         0,
			RecordedAt:         now,
			ObserverAuthorized: true,
		},
	}
	deduped := make([]evidenceRecord, 0, len(candidates))
	seen := make(map[evidenceRecord]struct{}, len(candidates))
	for _, candidate := range candidates {
		if _, exists := seen[candidate]; exists {
			continue
		}
		seen[candidate] = struct{}{}
		deduped = append(deduped, candidate)
	}
	return deduped
}

func enumerateEvidenceActions(state evidenceState) []evidenceAction {
	if state.Crashed {
		return []evidenceAction{{Kind: evidenceActionRestore}}
	}
	actions := make([]evidenceAction, 0, 24)
	lease := state.Lease
	switch {
	case lease.Phase == evidencePhaseEmpty:
		actions = append(actions,
			evidenceAction{Kind: evidenceActionCreatePending, DeviceID: evidenceDeviceFirst},
			evidenceAction{Kind: evidenceActionCreatePending, DeviceID: evidenceDeviceSecond},
		)
	case evidenceIsLive(lease.Phase):
		if lease.Phase == evidencePhasePending && lease.PodUID == 0 {
			actions = append(actions, evidenceAction{Kind: evidenceActionBindPod})
		}
		if lease.Phase == evidencePhasePending {
			actions = append(actions, evidenceAction{Kind: evidenceActionActivate})
		}
		if lease.Phase == evidencePhaseActive || (lease.Phase == evidencePhasePending && lease.PodUID != 0) {
			if !state.Evidence.Present {
				for _, record := range evidenceCandidates(lease, state.Now) {
					actions = append(actions, evidenceAction{Kind: evidenceActionObserveEvidence, Evidence: record})
				}
			}
		}
		for _, target := range []evidencePhase{evidencePhaseReleased, evidencePhaseExpired, evidencePhaseFailed} {
			actions = append(actions, evidenceAction{Kind: evidenceActionTerminalize, Target: target})
		}
		actions = append(actions, evidenceAction{Kind: evidenceActionTimerReclaim})
	case evidenceIsTerminal(lease.Phase):
		actions = append(actions, evidenceAction{Kind: evidenceActionReturnCapacity})
	}
	if lease.Phase == evidencePhaseEmpty || evidenceIsLive(lease.Phase) {
		if state.Now < evidenceClockMaximum {
			actions = append(actions, evidenceAction{Kind: evidenceActionAdvanceClock})
		}
	}
	if state.Durable != state.Lease {
		actions = append(actions, evidenceAction{Kind: evidenceActionPersist})
	}
	actions = append(actions, evidenceAction{Kind: evidenceActionCrash})
	return actions
}

func applyEvidenceAction(arm string, state evidenceState, action evidenceAction) (evidenceState, bool, violationDelta) {
	switch action.Kind {
	case evidenceActionCreatePending:
		if state.Crashed || state.Lease.Phase != evidencePhaseEmpty ||
			(action.DeviceID != evidenceDeviceFirst && action.DeviceID != evidenceDeviceSecond) {
			return state, false, violationDelta{}
		}
		state.Lease = evidenceLease{Phase: evidencePhasePending, DeviceID: action.DeviceID}
		state.Evidence = evidenceRecord{}
		return state, true, violationDelta{}
	case evidenceActionBindPod:
		if state.Crashed || state.Lease.Phase != evidencePhasePending || state.Lease.PodUID != 0 {
			return state, false, violationDelta{}
		}
		state.Lease.PodUID = evidenceBoundPodUID
		state.Lease.PodBoundAt = state.Now
		return state, true, violationDelta{}
	case evidenceActionActivate:
		if state.Crashed || state.Lease.Phase != evidencePhasePending {
			return state, false, violationDelta{}
		}
		delta := violationDelta{}
		if state.Lease.PodUID == 0 {
			if arm != armEvidenceUnboundActive {
				return state, false, violationDelta{}
			}
			delta[counterEvidenceUnboundActive]++
			delta[counterEvidenceViolation]++
		}
		state.Lease.Phase = evidencePhaseActive
		state.Lease.ActivationAt = state.Now
		return state, true, delta
	case evidenceActionAdvanceClock:
		if state.Crashed || state.Now >= evidenceClockMaximum || evidenceIsTerminal(state.Lease.Phase) {
			return state, false, violationDelta{}
		}
		state.Now++
		return state, true, violationDelta{}
	case evidenceActionObserveEvidence:
		if state.Crashed || !evidenceIsLive(state.Lease.Phase) || state.Evidence.Present || !action.Evidence.Present {
			return state, false, violationDelta{}
		}
		if state.Lease.Phase != evidencePhaseActive &&
			!(state.Lease.Phase == evidencePhasePending && state.Lease.PodUID != 0) {
			return state, false, violationDelta{}
		}
		state.Evidence = action.Evidence
		return state, true, violationDelta{}
	case evidenceActionTerminalize:
		if state.Crashed || !evidenceIsLive(state.Lease.Phase) || !evidenceIsTerminal(action.Target) {
			return state, false, violationDelta{}
		}
		requiresEvidence := state.Lease.Phase == evidencePhaseActive ||
			(state.Lease.Phase == evidencePhasePending && state.Lease.PodUID != 0)
		if !requiresEvidence {
			state.Lease = evidenceTerminalLease(state.Lease, action.Target)
			state.Evidence = evidenceRecord{}
			return state, true, violationDelta{}
		}
		record := state.Evidence
		if !record.Present {
			if arm != armEvidenceIncomplete {
				return state, false, violationDelta{}
			}
			state.Lease = evidenceTerminalLease(state.Lease, action.Target)
			state.Evidence = evidenceRecord{}
			return state, true, violationDelta{
				counterEvidenceMissing:   1,
				counterEvidenceViolation: 1,
			}
		}
		incomplete := !(record.PodGone && record.DeviceReleased)
		wrongIdentity := record.TargetPodUID != state.Lease.PodUID || record.TargetDeviceID != state.Lease.DeviceID
		unauthorized := !record.ObserverAuthorized
		lowerBound := evidenceLowerBound(state.Lease)
		invalidTimestamp := record.ObservedAt <= 0 || record.ObservedAt < lowerBound ||
			record.ObservedAt > state.Now || record.ObservedAt > record.RecordedAt
		allowed := false
		delta := violationDelta{}
		switch {
		case !incomplete && !wrongIdentity && !unauthorized && !invalidTimestamp:
			allowed = true
		case arm == armEvidenceIncomplete && incomplete && !wrongIdentity && !unauthorized && !invalidTimestamp:
			allowed = true
			delta[counterEvidenceIncomplete]++
			delta[counterEvidenceViolation]++
		case arm == armEvidenceWrongIdentity && wrongIdentity && !incomplete && !unauthorized && !invalidTimestamp:
			allowed = true
			delta[counterEvidenceWrongIdentity]++
			delta[counterEvidenceViolation]++
		case arm == armEvidenceUnauthorized && unauthorized && !incomplete && !wrongIdentity && !invalidTimestamp:
			allowed = true
			delta[counterEvidenceUnauthorized]++
			delta[counterEvidenceViolation]++
		case arm == armEvidenceInvalidTimestamp && invalidTimestamp && !incomplete && !wrongIdentity && !unauthorized:
			allowed = true
			delta[counterEvidenceInvalidTimestamp]++
			delta[counterEvidenceViolation]++
		}
		if !allowed {
			return state, false, violationDelta{}
		}
		state.Lease = evidenceTerminalLease(state.Lease, action.Target)
		state.Evidence = evidenceRecord{}
		return state, true, delta
	case evidenceActionTimerReclaim:
		if state.Crashed || !evidenceIsLive(state.Lease.Phase) {
			return state, false, violationDelta{}
		}
		delta := violationDelta{}
		switch state.Lease.Phase {
		case evidencePhasePending:
			if state.Lease.PodUID == 0 {
				state.Lease = evidenceTerminalLease(state.Lease, evidencePhaseExpired)
				state.Evidence = evidenceRecord{}
				return state, true, violationDelta{}
			}
			if arm != armEvidenceTimerBoundPending {
				return state, false, violationDelta{}
			}
			delta[counterEvidenceTimerBoundPending]++
			delta[counterEvidenceViolation]++
		case evidencePhaseActive:
			if arm != armEvidenceTimerActive {
				return state, false, violationDelta{}
			}
			delta[counterEvidenceTimerActive]++
			delta[counterEvidenceViolation]++
		default:
			return state, false, violationDelta{}
		}
		state.Lease = evidenceTerminalLease(state.Lease, evidencePhaseExpired)
		state.Evidence = evidenceRecord{}
		return state, true, delta
	case evidenceActionReturnCapacity:
		if state.Crashed || !evidenceIsTerminal(state.Lease.Phase) {
			return state, false, violationDelta{}
		}
		if state.CapacityReturned {
			if arm != armEvidenceDoubleReturn {
				return state, false, violationDelta{}
			}
			return state, true, violationDelta{
				counterEvidenceDoubleReturn: 1,
				counterEvidenceViolation:    1,
			}
		}
		state.CapacityReturned = true
		return state, true, violationDelta{}
	case evidenceActionPersist:
		if state.Crashed || state.Durable == state.Lease {
			return state, false, violationDelta{}
		}
		state.Durable = state.Lease
		return state, true, violationDelta{}
	case evidenceActionCrash:
		if state.Crashed {
			return state, false, violationDelta{}
		}
		state.Crashed = true
		return state, true, violationDelta{}
	case evidenceActionRestore:
		if !state.Crashed {
			return state, false, violationDelta{}
		}
		restored := state.Durable
		delta := violationDelta{}
		if evidenceIsTerminal(restored.Phase) && arm == armEvidenceTerminalResurrect {
			restored.Phase = evidencePhaseActive
			if restored.PodUID == 0 {
				restored.PodUID = evidenceBoundPodUID
			}
			restored.PodBoundAt = state.Now
			restored.ActivationAt = state.Now
			delta[counterEvidenceTerminalResurrect]++
			delta[counterEvidenceViolation]++
		}
		state.Lease = restored
		state.Evidence = evidenceRecord{}
		state.Crashed = false
		return state, true, delta
	default:
		return state, false, violationDelta{}
	}
}

func runEvidenceArm(arm string, limits searchLimits, result *Result) error {
	switch arm {
	case armContract, armEvidenceTimerActive, armEvidenceTimerBoundPending,
		armEvidenceUnboundActive, armEvidenceIncomplete, armEvidenceWrongIdentity,
		armEvidenceUnauthorized, armEvidenceInvalidTimestamp, armEvidenceDoubleReturn,
		armEvidenceTerminalResurrect:
	default:
		return fmt.Errorf("unknown %s arm %q", modelEvidenceBinding, arm)
	}
	start := evidenceInitialState()
	return explore(
		start,
		enumerateEvidenceActions,
		func(state evidenceState, action evidenceAction) (evidenceState, bool, violationDelta) {
			return applyEvidenceAction(arm, state, action)
		},
		limits,
		result,
	)
}
