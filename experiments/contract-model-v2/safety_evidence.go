package main

import "fmt"

const evidencePodCount = 2

type evidencePodPhase uint8

const (
	evidencePhaseEmpty evidencePodPhase = iota
	evidencePhasePending
	evidencePhaseActive
	evidencePhaseReleased
	evidencePhaseExpired
	evidencePhaseFailed
)

type EvidencePod struct {
	Phase          evidencePodPhase
	PodGone        bool
	DeviceReleased bool
}

type EvidenceState struct {
	Pods [evidencePodCount]EvidencePod
}

type evidenceActionKind uint8

const (
	evidenceActionAdmit evidenceActionKind = iota
	evidenceActionActivate
	evidenceActionObservePodGone
	evidenceActionObserveDeviceReleased
	evidenceActionRelease
)

type evidenceAction struct {
	Kind   evidenceActionKind
	Pod    int
	Target evidencePodPhase
}

func evidenceInitialState() EvidenceState {
	return EvidenceState{}
}

func evidenceIsLive(phase evidencePodPhase) bool {
	return phase == evidencePhasePending || phase == evidencePhaseActive
}

func evidenceHasLive(state EvidenceState) bool {
	for _, pod := range state.Pods {
		if evidenceIsLive(pod.Phase) {
			return true
		}
	}
	return false
}

func evidenceIsTerminal(phase evidencePodPhase) bool {
	return phase == evidencePhaseReleased || phase == evidencePhaseExpired || phase == evidencePhaseFailed
}

func enumerateEvidenceActions(state EvidenceState) []evidenceAction {
	actions := make([]evidenceAction, 0, 12)
	hasLive := evidenceHasLive(state)
	for podIndex := 0; podIndex < evidencePodCount; podIndex++ {
		pod := state.Pods[podIndex]
		switch pod.Phase {
		case evidencePhaseEmpty:
			if !hasLive {
				actions = append(actions, evidenceAction{Kind: evidenceActionAdmit, Pod: podIndex})
			}
		case evidencePhasePending:
			actions = append(actions,
				evidenceAction{Kind: evidenceActionActivate, Pod: podIndex},
				evidenceAction{Kind: evidenceActionRelease, Pod: podIndex, Target: evidencePhaseReleased},
				evidenceAction{Kind: evidenceActionRelease, Pod: podIndex, Target: evidencePhaseExpired},
				evidenceAction{Kind: evidenceActionRelease, Pod: podIndex, Target: evidencePhaseFailed},
			)
		case evidencePhaseActive:
			if !pod.PodGone {
				actions = append(actions, evidenceAction{Kind: evidenceActionObservePodGone, Pod: podIndex})
			}
			if !pod.DeviceReleased {
				actions = append(actions, evidenceAction{Kind: evidenceActionObserveDeviceReleased, Pod: podIndex})
			}
			actions = append(actions,
				evidenceAction{Kind: evidenceActionRelease, Pod: podIndex, Target: evidencePhaseReleased},
				evidenceAction{Kind: evidenceActionRelease, Pod: podIndex, Target: evidencePhaseExpired},
				evidenceAction{Kind: evidenceActionRelease, Pod: podIndex, Target: evidencePhaseFailed},
			)
		}
	}
	return actions
}

func applyEvidenceAction(arm string, state EvidenceState, action evidenceAction) (EvidenceState, bool, violationDelta) {
	pod := state.Pods[action.Pod]
	switch action.Kind {
	case evidenceActionAdmit:
		if pod.Phase != evidencePhaseEmpty || evidenceHasLive(state) {
			return state, false, violationDelta{}
		}
		state.Pods[action.Pod] = EvidencePod{Phase: evidencePhasePending}
		return state, true, violationDelta{}
	case evidenceActionActivate:
		if pod.Phase != evidencePhasePending {
			return state, false, violationDelta{}
		}
		state.Pods[action.Pod] = EvidencePod{Phase: evidencePhaseActive}
		return state, true, violationDelta{}
	case evidenceActionObservePodGone:
		if pod.Phase != evidencePhaseActive || pod.PodGone {
			return state, false, violationDelta{}
		}
		pod.PodGone = true
		state.Pods[action.Pod] = pod
		return state, true, violationDelta{}
	case evidenceActionObserveDeviceReleased:
		if pod.Phase != evidencePhaseActive || pod.DeviceReleased {
			return state, false, violationDelta{}
		}
		pod.DeviceReleased = true
		state.Pods[action.Pod] = pod
		return state, true, violationDelta{}
	case evidenceActionRelease:
		if !evidenceIsTerminal(action.Target) {
			return state, false, violationDelta{}
		}
		switch pod.Phase {
		case evidencePhasePending:
			state.Pods[action.Pod] = EvidencePod{Phase: action.Target}
			return state, true, violationDelta{}
		case evidencePhaseActive:
			missingEvidence := !pod.PodGone || !pod.DeviceReleased
			if missingEvidence && arm != armReleaseWithoutUnprepare {
				return state, false, violationDelta{}
			}
			delta := violationDelta{}
			if missingEvidence {
				delta.c3PrematureRelease = 1
			}
			state.Pods[action.Pod] = EvidencePod{Phase: action.Target}
			return state, true, delta
		default:
			return state, false, violationDelta{}
		}
	default:
		return state, false, violationDelta{}
	}
}

func runEvidenceArm(arm string, result *Result) error {
	switch arm {
	case armContract, armReleaseWithoutUnprepare:
	default:
		return fmt.Errorf("unknown safety_evidence arm %q", arm)
	}
	start := evidenceInitialState()
	return explore(
		start,
		enumerateEvidenceActions,
		func(state EvidenceState, action evidenceAction) (EvidenceState, bool, violationDelta) {
			return applyEvidenceAction(arm, state, action)
		},
		nil,
		result,
	)
}
