package main

import "fmt"

const etcdMaxRevision uint8 = 3

// etcdFencingState models the authority term, leader election session, and
// object ModRevision. Writers attempt mutations carrying all three guards.
type etcdFencingState struct {
	Term     uint8
	Session  uint8
	Revision uint8
	Unsafe   bool
}

type etcdFencingActionKind uint8

const (
	etcdFencingActionFailover etcdFencingActionKind = iota
	etcdFencingActionAttempt
)

type etcdFencingAction struct {
	Kind     etcdFencingActionKind
	Term     uint8
	Session  uint8
	Revision uint8
}

func etcdFencingInitialState() etcdFencingState {
	return etcdFencingState{Term: 1, Session: 1, Revision: 1}
}

func enumerateEtcdFencingActions(state etcdFencingState) []etcdFencingAction {
	if state.Unsafe || state.Revision >= etcdMaxRevision {
		return nil
	}
	actions := make([]etcdFencingAction, 0, 13)
	if state.Term == 1 {
		actions = append(actions, etcdFencingAction{Kind: etcdFencingActionFailover})
	}
	for term := uint8(1); term <= 2; term++ {
		for session := uint8(1); session <= 2; session++ {
			for revision := uint8(1); revision <= etcdMaxRevision; revision++ {
				actions = append(actions, etcdFencingAction{
					Kind:     etcdFencingActionAttempt,
					Term:     term,
					Session:  session,
					Revision: revision,
				})
			}
		}
	}
	return actions
}

func etcdFencingAccepts(arm string, state etcdFencingState, action etcdFencingAction) bool {
	if action.Term < 1 || action.Term > 2 || action.Session < 1 || action.Session > 2 ||
		action.Revision < 1 || action.Revision > etcdMaxRevision {
		return false
	}
	termOK := action.Term == state.Term
	sessionOK := action.Session == state.Session
	revisionOK := action.Revision == state.Revision
	switch arm {
	case armContract:
		return termOK && sessionOK && revisionOK
	case armIgnoreTerm:
		return sessionOK && revisionOK
	case armIgnoreSession:
		return termOK && revisionOK
	case armIgnoreRevision:
		return termOK && sessionOK
	default:
		return false
	}
}

func applyEtcdFencingAction(arm string, state etcdFencingState, action etcdFencingAction) (etcdFencingState, bool) {
	if state.Unsafe || state.Revision >= etcdMaxRevision {
		return state, false
	}
	switch action.Kind {
	case etcdFencingActionFailover:
		if state.Term != 1 {
			return state, false
		}
		state.Term = 2
		state.Session = 2
		state.Revision++
		return state, true
	case etcdFencingActionAttempt:
		if !etcdFencingAccepts(arm, state, action) {
			return state, false
		}
		matches := action.Term == state.Term && action.Session == state.Session && action.Revision == state.Revision
		if !matches {
			state.Unsafe = true
			return state, true
		}
		state.Revision++
		return state, true
	default:
		return state, false
	}
}

func etcdFencingNextStates(arm string, state etcdFencingState) []etcdFencingState {
	actions := enumerateEtcdFencingActions(state)
	next := make([]etcdFencingState, 0, len(actions))
	for _, action := range actions {
		if applied, ok := applyEtcdFencingAction(arm, state, action); ok {
			next = append(next, applied)
		}
	}
	return next
}

func etcdFencingViolates(state etcdFencingState) bool {
	return state.Unsafe
}

func runEtcdFencing(arm string) (searchStats, error) {
	switch arm {
	case armContract, armIgnoreTerm, armIgnoreSession, armIgnoreRevision:
	default:
		return searchStats{}, fmt.Errorf("unknown etcd_fencing arm %q", arm)
	}
	return explore(
		etcdFencingInitialState(),
		func(state etcdFencingState) []etcdFencingState { return etcdFencingNextStates(arm, state) },
		etcdFencingViolates,
	)
}
