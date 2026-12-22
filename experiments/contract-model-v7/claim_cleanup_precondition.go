package main

// Abstract preallocated-claim UID values: 0 means the Create response carried
// no UID, 1 is the UID returned by Create and owned by this operation, and 2
// is a same-name claim replacement that appeared before cleanup Delete.
const (
	cleanupUIDNone uint8 = 0
	cleanupUIDOld  uint8 = 1
	cleanupUIDNew  uint8 = 2

	cleanupPhaseStart    uint8 = 0
	cleanupPhaseCaptured uint8 = 1
	cleanupPhaseReplaced uint8 = 2
	cleanupPhaseDone     uint8 = 3
)

type claimCleanupState struct {
	Phase           uint8
	CapturedUID     uint8
	LiveUID         uint8
	DeleteIssued    bool
	PreconditionUID uint8
	ObjectDeleted   bool
	DeletedUID      uint8
	Conflict        bool
	FailClosed      bool
}

func claimCleanupInitialState() claimCleanupState {
	return claimCleanupState{Phase: cleanupPhaseStart}
}

func claimCleanupWithUID(state claimCleanupState, precondition uint8) claimCleanupState {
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

func claimCleanupByName(state claimCleanupState) claimCleanupState {
	state.DeleteIssued = true
	state.PreconditionUID = cleanupUIDNone
	if state.LiveUID == cleanupUIDNone {
		state.ObjectDeleted = true
		state.DeletedUID = cleanupUIDNone
		return state
	}
	state.ObjectDeleted = true
	state.DeletedUID = state.LiveUID
	return state
}

func claimCleanupApplyArm(arm string, state claimCleanupState) claimCleanupState {
	next := state
	next.Phase = cleanupPhaseDone
	validIdentity := state.CapturedUID != cleanupUIDNone
	switch arm {
	case armContract:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		return claimCleanupWithUID(next, state.CapturedUID)
	case armDeleteByName:
		return claimCleanupByName(next)
	case armIgnoreUIDPrecondition:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		return claimCleanupByName(next)
	case armEmptyUIDDeletes:
		if !validIdentity {
			return claimCleanupByName(next)
		}
		return claimCleanupWithUID(next, state.CapturedUID)
	case armTrustObservedUID:
		// Mutant re-reads the live object and trusts its current UID instead
		// of the UID captured when the claim was created.
		if state.LiveUID == cleanupUIDNone {
			next.FailClosed = true
			return next
		}
		return claimCleanupWithUID(next, state.LiveUID)
	case armConflictFailOpen:
		if !validIdentity {
			next.FailClosed = true
			return next
		}
		outcome := claimCleanupWithUID(next, state.CapturedUID)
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

func claimCleanupNextStates(arm string, state claimCleanupState) []claimCleanupState {
	switch state.Phase {
	case cleanupPhaseStart:
		captured := state
		captured.Phase = cleanupPhaseCaptured
		captured.CapturedUID = cleanupUIDOld
		captured.LiveUID = cleanupUIDOld

		empty := state
		empty.Phase = cleanupPhaseCaptured
		empty.CapturedUID = cleanupUIDNone
		empty.LiveUID = cleanupUIDNone

		return []claimCleanupState{captured, empty}
	case cleanupPhaseCaptured:
		next := make([]claimCleanupState, 0, 2)
		if state.CapturedUID == cleanupUIDOld && state.LiveUID == cleanupUIDOld {
			replaced := state
			replaced.Phase = cleanupPhaseReplaced
			replaced.LiveUID = cleanupUIDNew
			next = append(next, replaced)
		}
		next = append(next, claimCleanupApplyArm(arm, state))
		return next
	case cleanupPhaseReplaced:
		return []claimCleanupState{claimCleanupApplyArm(arm, state)}
	default:
		return nil
	}
}

func claimCleanupViolates(state claimCleanupState) bool {
	if state.Phase != cleanupPhaseDone {
		return false
	}
	if state.CapturedUID == cleanupUIDNone {
		return state.DeleteIssued ||
			state.PreconditionUID != cleanupUIDNone ||
			state.ObjectDeleted ||
			state.DeletedUID != cleanupUIDNone ||
			state.Conflict ||
			!state.FailClosed
	}
	if state.LiveUID == state.CapturedUID {
		return !state.DeleteIssued ||
			state.PreconditionUID != state.CapturedUID ||
			state.Conflict ||
			!state.ObjectDeleted ||
			state.DeletedUID != state.CapturedUID ||
			state.FailClosed
	}
	return !state.DeleteIssued ||
		state.PreconditionUID != state.CapturedUID ||
		!state.Conflict ||
		state.ObjectDeleted ||
		state.DeletedUID != cleanupUIDNone ||
		!state.FailClosed
}

func runClaimCleanupPrecondition(arm string) (searchStats, error) {
	if err := checkArmName(modelClaimCleanupPrecondition, arm); err != nil {
		return searchStats{}, err
	}
	return explore(
		claimCleanupInitialState(),
		func(state claimCleanupState) []claimCleanupState {
			return claimCleanupNextStates(arm, state)
		},
		claimCleanupViolates,
	)
}
