package main

// Abstract ResourceClaim UID values: 0 means no observed/persisted UID, 1 is
// the old claim UID observed before deletion, and 2 is a same-name claim
// replacement with a new UID. BoundUID is 0 when identity is established from
// matching claim annotations/observation instead of a booking ClaimUID.
const (
	claimDelUIDNone uint8 = 0
	claimDelUIDOld  uint8 = 1
	claimDelUIDNew  uint8 = 2

	claimDelPhaseStart    uint8 = 0
	claimDelPhaseObserved uint8 = 1
	claimDelPhaseReplaced uint8 = 2
	claimDelPhaseDone     uint8 = 3
)

type claimDeleteState struct {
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

func claimDeleteInitialState() claimDeleteState {
	return claimDeleteState{
		Phase:    claimDelPhaseStart,
		BoundUID: claimDelUIDOld,
		LiveUID:  claimDelUIDOld,
	}
}

func claimDeleteWithUID(state claimDeleteState, precondition uint8) claimDeleteState {
	state.DeleteIssued = true
	state.PreconditionUID = precondition
	if state.LiveUID == precondition {
		state.ObjectDeleted = true
		state.DeletedUID = state.LiveUID
		return state
	}
	state.Conflict = true
	state.FailClosed = true
	return state
}

func claimDeleteByName(state claimDeleteState) claimDeleteState {
	state.DeleteIssued = true
	state.PreconditionUID = claimDelUIDNone
	if state.LiveUID == claimDelUIDNone {
		state.ObjectDeleted = true
		state.DeletedUID = claimDelUIDNone
		return state
	}
	state.ObjectDeleted = true
	state.DeletedUID = state.LiveUID
	return state
}

func claimDeleteApplyArm(arm string, state claimDeleteState) claimDeleteState {
	next := state
	next.Phase = claimDelPhaseDone
	validIdentity := state.ObservedUID != claimDelUIDNone &&
		(state.BoundUID == claimDelUIDNone || state.BoundUID == state.ObservedUID)
	switch arm {
	case armContract:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		return claimDeleteWithUID(next, state.ObservedUID)
	case armDeleteByName:
		return claimDeleteByName(next)
	case armIgnoreUIDPrecondition:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		return claimDeleteByName(next)
	case armEmptyUIDDeletes:
		if !validIdentity {
			if state.ObservedUID == claimDelUIDNone {
				return claimDeleteByName(next)
			}
			next.FailClosed = true
			return next
		}
		return claimDeleteWithUID(next, state.ObservedUID)
	case armTrustObservedUID:
		if state.ObservedUID == claimDelUIDNone {
			next.FailClosed = true
			return next
		}
		return claimDeleteWithUID(next, state.ObservedUID)
	case armConflictFailOpen:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		outcome := claimDeleteWithUID(next, state.ObservedUID)
		if outcome.Conflict && !outcome.ObjectDeleted {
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

func claimDeleteNextStates(arm string, state claimDeleteState) []claimDeleteState {
	switch state.Phase {
	case claimDelPhaseStart:
		bound := state
		bound.Phase = claimDelPhaseObserved
		bound.ObservedUID = claimDelUIDOld
		bound.LiveUID = claimDelUIDOld

		annotations := state
		annotations.Phase = claimDelPhaseObserved
		annotations.BoundUID = claimDelUIDNone
		annotations.ObservedUID = claimDelUIDOld
		annotations.LiveUID = claimDelUIDOld

		empty := state
		empty.Phase = claimDelPhaseObserved
		empty.ObservedUID = claimDelUIDNone
		empty.LiveUID = claimDelUIDNone

		mismatch := state
		mismatch.Phase = claimDelPhaseObserved
		mismatch.ObservedUID = claimDelUIDNew
		mismatch.LiveUID = claimDelUIDNew

		return []claimDeleteState{bound, annotations, empty, mismatch}
	case claimDelPhaseObserved:
		next := make([]claimDeleteState, 0, 2)
		if state.ObservedUID == claimDelUIDOld && state.LiveUID == claimDelUIDOld {
			replaced := state
			replaced.Phase = claimDelPhaseReplaced
			replaced.LiveUID = claimDelUIDNew
			next = append(next, replaced)
		}
		next = append(next, claimDeleteApplyArm(arm, state))
		return next
	case claimDelPhaseReplaced:
		return []claimDeleteState{claimDeleteApplyArm(arm, state)}
	default:
		return nil
	}
}

func claimDeleteViolates(state claimDeleteState) bool {
	if state.Phase != claimDelPhaseDone {
		return false
	}
	validIdentity := state.ObservedUID != claimDelUIDNone &&
		(state.BoundUID == claimDelUIDNone || state.BoundUID == state.ObservedUID)
	if !validIdentity {
		return state.DeleteIssued ||
			state.PreconditionUID != claimDelUIDNone ||
			state.ObjectDeleted ||
			state.DeletedUID != claimDelUIDNone ||
			state.Conflict ||
			!state.FailClosed
	}
	if state.LiveUID == state.ObservedUID {
		return !state.DeleteIssued ||
			state.PreconditionUID != state.ObservedUID ||
			state.Conflict ||
			!state.ObjectDeleted ||
			state.DeletedUID != state.ObservedUID ||
			state.FailClosed
	}
	return !state.DeleteIssued ||
		state.PreconditionUID != state.ObservedUID ||
		!state.Conflict ||
		state.ObjectDeleted ||
		state.DeletedUID != claimDelUIDNone ||
		!state.FailClosed
}

func runClaimDeletePrecondition(arm string) (searchStats, error) {
	if err := checkArmName(modelClaimDeletePrecondition, arm); err != nil {
		return searchStats{}, err
	}
	return explore(
		claimDeleteInitialState(),
		func(state claimDeleteState) []claimDeleteState {
			return claimDeleteNextStates(arm, state)
		},
		claimDeleteViolates,
	)
}
