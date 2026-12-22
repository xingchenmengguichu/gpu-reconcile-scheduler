package main

// UID values are abstract: 0 means no persisted/live UID, 1 is the original
// Pod UID, and 2 is a same-name Pod reused with a new UID after the crash.
const (
	resetUIDNone         = 0
	resetUIDOld          = 1
	resetUIDNew          = 2
	resetPhaseStart      = 0
	resetPhasePodCreated = 1
	resetPhaseCrashed    = 2
	resetPhaseReused     = 3
	resetPhaseDone       = 4
)

type reservationResetState struct {
	Phase                 uint8
	PersistedUID          uint8
	LivePodUID            uint8
	ClaimAllocated        bool
	PodDeleted            bool
	WrongPodDeleted       bool
	ClaimDeleted          bool
	AllocatedClaimDeleted bool
	RequestPresent        bool
	ResetDone             bool
}

func reservationResetInitialState() reservationResetState {
	return reservationResetState{Phase: resetPhaseStart, RequestPresent: true}
}

func reservationResetDeletesPod(arm string, state reservationResetState) bool {
	switch arm {
	case armContract, armDeleteAllocatedClaim, armDropRequestOnReset:
		return state.PersistedUID != resetUIDNone &&
			state.LivePodUID != resetUIDNone &&
			state.PersistedUID == state.LivePodUID
	case armDeletePodByName:
		return state.LivePodUID != resetUIDNone
	default:
		return false
	}
}

func reservationResetDeletesClaim(arm string, state reservationResetState, podDeleted bool) bool {
	switch arm {
	case armContract:
		return !state.ClaimAllocated && podDeleted
	case armDeleteAllocatedClaim:
		return true
	case armDeletePodByName, armDropRequestOnReset:
		return !state.ClaimAllocated && podDeleted
	default:
		return false
	}
}

func reservationResetDropsRequest(arm string) bool {
	return arm == armDropRequestOnReset
}

func reservationResetNextStates(arm string, state reservationResetState) []reservationResetState {
	switch state.Phase {
	case resetPhaseStart:
		candidate := state
		candidate.Phase = resetPhasePodCreated
		candidate.LivePodUID = resetUIDOld
		return []reservationResetState{candidate}
	case resetPhasePodCreated:
		next := make([]reservationResetState, 0, 3)
		if state.PersistedUID == resetUIDNone {
			candidate := state
			candidate.PersistedUID = resetUIDOld
			next = append(next, candidate)
		}
		if !state.ClaimAllocated {
			candidate := state
			candidate.ClaimAllocated = true
			next = append(next, candidate)
		}
		candidate := state
		candidate.Phase = resetPhaseCrashed
		next = append(next, candidate)
		return next
	case resetPhaseCrashed, resetPhaseReused:
		next := make([]reservationResetState, 0, 3)
		if !state.ClaimAllocated {
			candidate := state
			candidate.ClaimAllocated = true
			next = append(next, candidate)
		}
		if state.Phase == resetPhaseCrashed && state.LivePodUID == resetUIDOld {
			candidate := state
			candidate.Phase = resetPhaseReused
			candidate.LivePodUID = resetUIDNew
			next = append(next, candidate)
		}
		deletePod := reservationResetDeletesPod(arm, state) && state.LivePodUID != resetUIDNone
		podDeleted := deletePod
		wrongPodDeleted := deletePod &&
			(state.PersistedUID == resetUIDNone || state.PersistedUID != state.LivePodUID)
		deleteClaim := reservationResetDeletesClaim(arm, state, podDeleted)
		allocatedClaimDeleted := deleteClaim && state.ClaimAllocated
		candidate := state
		candidate.Phase = resetPhaseDone
		candidate.PodDeleted = podDeleted
		candidate.WrongPodDeleted = wrongPodDeleted
		candidate.ClaimDeleted = deleteClaim
		candidate.AllocatedClaimDeleted = allocatedClaimDeleted
		if reservationResetDropsRequest(arm) {
			candidate.RequestPresent = false
		}
		candidate.ResetDone = true
		next = append(next, candidate)
		return next
	default:
		return nil
	}
}

func reservationResetViolates(state reservationResetState) bool {
	return state.WrongPodDeleted || state.AllocatedClaimDeleted || !state.RequestPresent
}

func runReservationResetIdentity(arm string) (searchStats, error) {
	if err := checkArmName(modelReservationResetIdentity, arm); err != nil {
		return searchStats{}, err
	}
	return explore(
		reservationResetInitialState(),
		func(state reservationResetState) []reservationResetState {
			return reservationResetNextStates(arm, state)
		},
		reservationResetViolates,
	)
}
