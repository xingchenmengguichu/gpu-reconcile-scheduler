package main

// UID values are abstract: 0 means an object with no observed/persisted UID,
// 1 is the old Pod UID observed before deletion, and 2 is a same-name Pod
// replacement with a new UID. BoundUID is 0 when the booking carried no UID
// and identity was established from matching annotations/observation.
const (
	podDelUIDNone uint8 = 0
	podDelUIDOld  uint8 = 1
	podDelUIDNew  uint8 = 2

	podDelPhaseStart    uint8 = 0
	podDelPhaseObserved uint8 = 1
	podDelPhaseReplaced uint8 = 2
	podDelPhaseDone     uint8 = 3
)

type podDeleteState struct {
	Phase           uint8
	BoundUID        uint8
	ObservedUID     uint8
	LiveUID         uint8
	DeleteIssued    bool
	PreconditionUID uint8
	ObjectDeleted   bool
	DeletedUID      uint8
	Conflict        bool
	FailClosed      bool
}

func podDeleteInitialState() podDeleteState {
	return podDeleteState{
		Phase:    podDelPhaseStart,
		BoundUID: podDelUIDOld,
		LiveUID:  podDelUIDOld,
	}
}

func podDeleteWithUID(state podDeleteState, precondition uint8) podDeleteState {
	state.DeleteIssued = true
	state.PreconditionUID = precondition
	if state.LiveUID == precondition {
		state.ObjectDeleted = true
		state.DeletedUID = state.LiveUID
		return state
	}
	// A same-name replacement has a different UID: the API server/fake client
	// rejects the delete with a conflict and the replacement survives.
	state.Conflict = true
	state.FailClosed = true
	return state
}

func podDeleteByName(state podDeleteState) podDeleteState {
	state.DeleteIssued = true
	state.PreconditionUID = podDelUIDNone
	if state.LiveUID == podDelUIDNone {
		// Name deletion of a pathological object with an empty UID still acts
		// on the object; no valid UID identity was observed.
		state.ObjectDeleted = true
		state.DeletedUID = podDelUIDNone
		return state
	}
	state.ObjectDeleted = true
	state.DeletedUID = state.LiveUID
	return state
}

func podDeleteApplyArm(arm string, state podDeleteState) podDeleteState {
	next := state
	next.Phase = podDelPhaseDone
	validIdentity := state.ObservedUID != podDelUIDNone &&
		(state.BoundUID == podDelUIDNone || state.BoundUID == state.ObservedUID)
	switch arm {
	case armContract:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		return podDeleteWithUID(next, state.ObservedUID)
	case armDeleteByName:
		return podDeleteByName(next)
	case armIgnoreUIDPrecondition:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		return podDeleteByName(next)
	case armEmptyUIDDeletes:
		if !validIdentity {
			if state.ObservedUID == podDelUIDNone {
				return podDeleteByName(next)
			}
			next.FailClosed = true
			return next
		}
		return podDeleteWithUID(next, state.ObservedUID)
	case armTrustObservedUID:
		if state.ObservedUID == podDelUIDNone {
			next.FailClosed = true
			return next
		}
		return podDeleteWithUID(next, state.ObservedUID)
	case armConflictFailOpen:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		outcome := podDeleteWithUID(next, state.ObservedUID)
		if outcome.Conflict && !outcome.ObjectDeleted {
			// Mutant retries by name after the UID precondition conflict.
			outcome.ObjectDeleted = true
			outcome.DeletedUID = state.LiveUID
			outcome.FailClosed = false
		}
		return outcome
	case armSkipDelete:
		next.FailClosed = true
		return next
	default:
		next.FailClosed = true
		return next
	}
}

func podDeleteNextStates(arm string, state podDeleteState) []podDeleteState {
	switch state.Phase {
	case podDelPhaseStart:
		bound := state
		bound.Phase = podDelPhaseObserved
		bound.ObservedUID = podDelUIDOld
		bound.LiveUID = podDelUIDOld

		annotations := state
		annotations.Phase = podDelPhaseObserved
		annotations.BoundUID = podDelUIDNone
		annotations.ObservedUID = podDelUIDOld
		annotations.LiveUID = podDelUIDOld

		empty := state
		empty.Phase = podDelPhaseObserved
		empty.ObservedUID = podDelUIDNone
		empty.LiveUID = podDelUIDNone

		mismatch := state
		mismatch.Phase = podDelPhaseObserved
		mismatch.ObservedUID = podDelUIDNew
		mismatch.LiveUID = podDelUIDNew

		return []podDeleteState{bound, annotations, empty, mismatch}
	case podDelPhaseObserved:
		next := make([]podDeleteState, 0, 2)
		if state.ObservedUID == podDelUIDOld && state.LiveUID == podDelUIDOld {
			replaced := state
			replaced.Phase = podDelPhaseReplaced
			replaced.LiveUID = podDelUIDNew
			next = append(next, replaced)
		}
		next = append(next, podDeleteApplyArm(arm, state))
		return next
	case podDelPhaseReplaced:
		return []podDeleteState{podDeleteApplyArm(arm, state)}
	default:
		return nil
	}
}

func podDeleteViolates(state podDeleteState) bool {
	if state.Phase != podDelPhaseDone {
		return false
	}
	validIdentity := state.ObservedUID != podDelUIDNone &&
		(state.BoundUID == podDelUIDNone || state.BoundUID == state.ObservedUID)
	if !validIdentity {
		// Missing or mismatched persisted/observed UID must fail closed without
		// issuing any delete.
		return state.DeleteIssued ||
			state.PreconditionUID != podDelUIDNone ||
			state.ObjectDeleted ||
			state.DeletedUID != podDelUIDNone ||
			state.Conflict ||
			!state.FailClosed
	}
	if state.LiveUID == state.ObservedUID {
		// Matching object: delete once with the observed UID precondition.
		return !state.DeleteIssued ||
			state.PreconditionUID != state.ObservedUID ||
			state.Conflict ||
			!state.ObjectDeleted ||
			state.DeletedUID != state.ObservedUID ||
			state.FailClosed
	}
	// Same-name replacement: the precondition delete must conflict and leave
	// the replacement alive.
	return !state.DeleteIssued ||
		state.PreconditionUID != state.ObservedUID ||
		!state.Conflict ||
		state.ObjectDeleted ||
		state.DeletedUID != podDelUIDNone ||
		!state.FailClosed
}

func runPodDeletePrecondition(arm string) (searchStats, error) {
	if err := checkArmName(modelPodDeletePrecondition, arm); err != nil {
		return searchStats{}, err
	}
	return explore(
		podDeleteInitialState(),
		func(state podDeleteState) []podDeleteState {
			return podDeleteNextStates(arm, state)
		},
		podDeleteViolates,
	)
}
