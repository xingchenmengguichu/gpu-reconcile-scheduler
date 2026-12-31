package lease

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type transitionPolicy struct {
	name   string
	strict bool
}

var transitionPolicies = []transitionPolicy{
	{name: "legacy", strict: false},
	{name: "active", strict: true},
}

type transitionSource struct {
	name  string
	state model.LeaseState
	bound bool
}

var transitionSources = []transitionSource{
	{name: "pending_bound", state: model.LeasePending, bound: true},
	{name: "pending_unbound", state: model.LeasePending, bound: false},
	{name: "active", state: model.LeaseActive, bound: true},
	{name: "released", state: model.LeaseReleased, bound: true},
	{name: "expired", state: model.LeaseExpired, bound: false},
	{name: "failed", state: model.LeaseFailed, bound: false},
}

func transitionSourcePod(source transitionSource) model.Pod {
	pod := model.Pod{ID: "pod-" + source.name, Slices: 1, MemoryMiB: 1024}
	if source.bound {
		pod.PodUID = "uid-" + source.name
	}
	return pod
}

func transitionEvidenceForLease(l model.Lease, atMillis int64) TerminalEvidence {
	return TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis:       atMillis,
		PodGoneAtMillis:        atMillis,
		DeviceReleasedAtMillis: atMillis,
		LeaseID:                l.ID,
		PodUID:                 l.PodUID,
		CardID:                 l.Placement.CardID,
		Node:                   l.Placement.Node,
		DeviceID:               l.DeviceID,
		PartitionID:            l.PartitionID,
		ClaimUID:               l.ClaimUID,
	}
}

func cloneTransitionHistoryForTest(history []model.LeaseTransition) []model.LeaseTransition {
	if len(history) == 0 {
		return nil
	}
	copied := make([]model.LeaseTransition, len(history))
	copy(copied, history)
	return copied
}

func liveTransitionSource(source transitionSource) bool {
	return source.state == model.LeasePending || source.state == model.LeaseActive
}

func sourceNeedsTerminalEvidence(source transitionSource) bool {
	return source.state == model.LeaseActive || (source.state == model.LeasePending && source.bound)
}

func liveWithoutEvidenceAllowed(source transitionSource, strict bool) bool {
	return liveTransitionSource(source) && (!strict || !sourceNeedsTerminalEvidence(source))
}

func activateAllowed(source transitionSource, strict bool) bool {
	if source.state != model.LeasePending {
		return false
	}
	return source.bound || !strict
}

func reclaimAllowed(source transitionSource, strict bool) bool {
	switch source.state {
	case model.LeasePending:
		return !source.bound
	case model.LeaseActive:
		return !strict
	default:
		return false
	}
}

func seedManagerSource(t *testing.T, strict bool, source transitionSource) (*Manager, model.Lease) {
	t.Helper()
	manager := New()
	if strict {
		manager = NewActive()
	}
	placement := activeTestPlacement()
	pod := transitionSourcePod(source)
	var current model.Lease
	switch source.state {
	case model.LeasePending:
		current = manager.Reserve(pod, placement, 1000)
	case model.LeaseActive:
		current = manager.Acquire(pod, placement, 1000)
	case model.LeaseReleased:
		base := manager.Acquire(pod, placement, 1000)
		evidence := transitionEvidenceForLease(base, 1200)
		updated, err := manager.ClaimWithEvidence(base.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 1200, evidence)
		if err != nil {
			t.Fatalf("seed released manager lease: %v", err)
		}
		current = updated
	case model.LeaseExpired:
		base := manager.Reserve(pod, placement, 1000)
		reclaimed := manager.Reclaim(2000, 500)
		if len(reclaimed) != 1 || reclaimed[0].ID != base.ID {
			t.Fatalf("seed expired manager lease: %+v", reclaimed)
		}
		current = reclaimed[0]
	case model.LeaseFailed:
		base := manager.Reserve(pod, placement, 1000)
		updated, ok := manager.Claim(base.ID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, 1200)
		if !ok {
			t.Fatalf("seed failed manager lease: %+v", updated)
		}
		current = updated
	default:
		t.Fatalf("unknown source state %q", source.state)
	}
	if current.ID == "" || current.State != source.state {
		t.Fatalf("seed %s/%s = %+v, want state %s", source.name, source.state, current, source.state)
	}
	if len(current.TransitionHistory) == 0 {
		t.Fatalf("seed %s/%s has empty transition history: %+v", source.name, source.state, current)
	}
	if err := model.ValidateLeaseTransitionHistory(current); err != nil {
		t.Fatalf("seed %s/%s history invalid: %v", source.name, source.state, err)
	}
	got, ok := manager.Get(current.ID)
	if !ok || !reflect.DeepEqual(got.TransitionHistory, current.TransitionHistory) {
		t.Fatalf("seed %s/%s Get mismatch: %+v ok=%v", source.name, source.state, got, ok)
	}
	return manager, got
}

func seedStoreSource(t *testing.T, strict bool, source transitionSource) (*Store, model.Lease) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "leases.json")
	var store *Store
	var err error
	if strict {
		store, err = OpenActiveStore(path)
	} else {
		store, err = OpenStore(path)
	}
	if err != nil {
		t.Fatal(err)
	}
	card := activeTestCard()
	placement := activeTestPlacement()
	pod := transitionSourcePod(source)
	var current model.Lease
	switch source.state {
	case model.LeasePending:
		created, replayed, err := store.ReserveWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "seed-reserve"})
		if err != nil || replayed {
			t.Fatalf("seed pending reserve = %+v replayed=%v err=%v", created, replayed, err)
		}
		current = created
	case model.LeaseActive:
		created, replayed, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "seed-admit"})
		if err != nil || replayed {
			t.Fatalf("seed active admit = %+v replayed=%v err=%v", created, replayed, err)
		}
		current = created
	case model.LeaseReleased:
		base, _, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "seed-admit"})
		if err != nil {
			t.Fatalf("seed released admit: %v", err)
		}
		evidence := transitionEvidenceForLease(base, 1200)
		updated, err := store.CompleteWithEvidence(base.ID, 1200, evidence)
		if err != nil {
			t.Fatalf("seed released complete: %v", err)
		}
		current = updated
	case model.LeaseExpired:
		base, _, err := store.ReserveWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "seed-reserve"})
		if err != nil {
			t.Fatalf("seed expired reserve: %v", err)
		}
		reclaimed, err := store.Reclaim(2000, 500)
		if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != base.ID {
			t.Fatalf("seed expired reclaim = %+v err=%v", reclaimed, err)
		}
		current = reclaimed[0]
	case model.LeaseFailed:
		base, _, err := store.ReserveWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "seed-reserve"})
		if err != nil {
			t.Fatalf("seed failed reserve: %v", err)
		}
		updated, err := store.Abort(base.ID, 1200)
		if err != nil {
			t.Fatalf("seed failed abort: %v", err)
		}
		current = updated
	default:
		t.Fatalf("unknown source state %q", source.state)
	}
	if current.ID == "" || current.State != source.state {
		t.Fatalf("seed store %s/%s = %+v, want state %s", source.name, source.state, current, source.state)
	}
	if len(current.TransitionHistory) == 0 {
		t.Fatalf("seed store %s/%s has empty transition history: %+v", source.name, source.state, current)
	}
	if err := model.ValidateLeaseTransitionHistory(current); err != nil {
		t.Fatalf("seed store %s/%s history invalid: %v", source.name, source.state, err)
	}
	got, ok := store.Manager().Get(current.ID)
	if !ok || !reflect.DeepEqual(got.TransitionHistory, current.TransitionHistory) {
		t.Fatalf("seed store %s/%s Get mismatch: %+v ok=%v", source.name, source.state, got, ok)
	}
	return store, got
}

type managerOperationCase struct {
	name          string
	operation     string
	target        model.LeaseState
	stateChanging bool
	rejectError   bool
	allow         func(source transitionSource, strict bool) bool
	run           func(manager *Manager, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error)
}

func managerOperationCases() []managerOperationCase {
	cases := []managerOperationCase{
		{
			name: "activate", operation: "activate", target: model.LeaseActive, stateChanging: true,
			allow: activateAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.Activate(current.ID, now)
				return updated, ok, nil
			},
		},
		{
			name: "activate_all", operation: "activate", target: model.LeaseActive, stateChanging: true,
			allow: activateAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.ActivateAll([]string{current.ID}, now)
				if ok && len(updated) == 1 {
					return updated[0], true, nil
				}
				return model.Lease{}, false, nil
			},
		},
		{
			name: "release", operation: "release", target: model.LeaseReleased, stateChanging: true, rejectError: false,
			allow: liveWithoutEvidenceAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.Release(current.ID, model.LeaseReleased, now)
				return updated, ok, nil
			},
		},
		{
			name: "release_expired", operation: "release", target: model.LeaseExpired, stateChanging: true,
			allow: liveWithoutEvidenceAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.Release(current.ID, model.LeaseExpired, now)
				return updated, ok, nil
			},
		},
		{
			name: "release_failed", operation: "release", target: model.LeaseFailed, stateChanging: true,
			allow: liveWithoutEvidenceAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.Release(current.ID, model.LeaseFailed, now)
				return updated, ok, nil
			},
		},
		{
			name: "release_with_evidence_released", operation: "release", target: model.LeaseReleased, stateChanging: true, rejectError: true,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(manager *Manager, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error) {
				updated, err := manager.ReleaseWithEvidence(current.ID, model.LeaseReleased, now, evidence)
				return updated, err == nil, err
			},
		},
		{
			name: "release_with_evidence_failed", operation: "release", target: model.LeaseFailed, stateChanging: true, rejectError: true,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(manager *Manager, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error) {
				updated, err := manager.ReleaseWithEvidence(current.ID, model.LeaseFailed, now, evidence)
				return updated, err == nil, err
			},
		},
		{
			name: "claim_released", operation: "claim", target: model.LeaseReleased, stateChanging: true,
			allow: liveWithoutEvidenceAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.Claim(current.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseReleased, now)
				return updated, ok, nil
			},
		},
		{
			name: "claim_expired", operation: "claim", target: model.LeaseExpired, stateChanging: true,
			allow: liveWithoutEvidenceAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.Claim(current.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseExpired, now)
				return updated, ok, nil
			},
		},
		{
			name: "claim_failed", operation: "claim", target: model.LeaseFailed, stateChanging: true,
			allow: liveWithoutEvidenceAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, ok := manager.Claim(current.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseFailed, now)
				return updated, ok, nil
			},
		},
		{
			name: "claim_with_evidence_released", operation: "claim", target: model.LeaseReleased, stateChanging: true, rejectError: true,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(manager *Manager, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error) {
				updated, err := manager.ClaimWithEvidence(current.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseReleased, now, evidence)
				return updated, err == nil, err
			},
		},
		{
			name: "claim_with_evidence_failed", operation: "claim", target: model.LeaseFailed, stateChanging: true, rejectError: true,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(manager *Manager, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error) {
				updated, err := manager.ClaimWithEvidence(current.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseFailed, now, evidence)
				return updated, err == nil, err
			},
		},
		{
			name: "reclaim", operation: "reclaim", target: model.LeaseExpired, stateChanging: true,
			allow: reclaimAllowed,
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				reclaimed := manager.Reclaim(now, 1000)
				for _, expired := range reclaimed {
					if expired.ID == current.ID {
						return expired, true, nil
					}
				}
				return model.Lease{}, false, nil
			},
		},
		{
			name: "mark_active", stateChanging: false,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(manager *Manager, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				ok := manager.MarkActive(current.ID, now)
				return model.Lease{}, ok, nil
			},
		},
	}
	return cases
}

func TestManagerTransitionHistoryMatrix(t *testing.T) {
	now := int64(5000)
	for _, policy := range transitionPolicies {
		for _, source := range transitionSources {
			for _, operation := range managerOperationCases() {
				name := policy.name + "/" + source.name + "/" + operation.name
				t.Run(name, func(t *testing.T) {
					manager, initial := seedManagerSource(t, policy.strict, source)
					beforeHistory := cloneTransitionHistoryForTest(initial.TransitionHistory)
					evidence := transitionEvidenceForLease(initial, now)
					wantApplied := operation.allow(source, policy.strict)

					updated, applied, err := operation.run(manager, initial, now, evidence)
					if applied != wantApplied {
						t.Fatalf("applied = %v, want %v (updated=%+v err=%v)", applied, wantApplied, updated, err)
					}
					if wantApplied {
						if err != nil {
							t.Fatalf("unexpected error on success: %v", err)
						}
					} else if operation.rejectError {
						if err == nil {
							t.Fatal("rejected transition returned nil error")
						}
					} else if err != nil {
						t.Fatalf("unexpected error on boolean rejection: %v", err)
					}

					final, ok := manager.Get(initial.ID)
					if !ok {
						t.Fatalf("lease %s disappeared", initial.ID)
					}
					if wantApplied && operation.stateChanging {
						if final.State != operation.target {
							t.Fatalf("final state = %q, want %q", final.State, operation.target)
						}
						if len(final.TransitionHistory) != len(beforeHistory)+1 {
							t.Fatalf("history length = %d, want %d: %+v", len(final.TransitionHistory), len(beforeHistory)+1, final.TransitionHistory)
						}
						wantTransition := model.LeaseTransition{
							Sequence:  len(beforeHistory) + 1,
							FromState: initial.State,
							ToState:   operation.target,
							Operation: operation.operation,
							AtMillis:  now,
						}
						if got := final.TransitionHistory[len(final.TransitionHistory)-1]; got != wantTransition {
							t.Fatalf("last transition = %+v, want %+v", got, wantTransition)
						}
						if updated.ID != "" && (updated.State != final.State || !reflect.DeepEqual(updated.TransitionHistory, final.TransitionHistory)) {
							t.Fatalf("returned lease = %+v, want state %q history %+v", updated, final.State, final.TransitionHistory)
						}
					} else {
						if final.State != initial.State {
							t.Fatalf("unchanged transition moved state %q -> %q", initial.State, final.State)
						}
						if !reflect.DeepEqual(final.TransitionHistory, beforeHistory) {
							t.Fatalf("history changed without state change: %+v -> %+v", beforeHistory, final.TransitionHistory)
						}
						if updated.ID != "" && !reflect.DeepEqual(updated.TransitionHistory, beforeHistory) {
							t.Fatalf("returned lease history changed without state change: %+v", updated.TransitionHistory)
						}
					}
					if err := model.ValidateLeaseTransitionHistory(final); err != nil {
						t.Fatalf("final history invalid: %v", err)
					}
				})
			}
		}
	}
}

type storeOperationCase struct {
	name                 string
	operation            string
	target               model.LeaseState
	stateChanging        bool
	returnsErrorOnReject bool
	allow                func(source transitionSource, strict bool) bool
	run                  func(store *Store, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error)
}

func storeOperationCases() []storeOperationCase {
	return []storeOperationCase{
		{
			name: "activate", operation: "activate", target: model.LeaseActive, stateChanging: true, returnsErrorOnReject: true,
			allow: activateAllowed,
			run: func(store *Store, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.ActivateWithOptions(current.ID, now, TransitionOptions{})
				return updated, err == nil, err
			},
		},
		{
			name: "complete", operation: "complete", target: model.LeaseReleased, stateChanging: true, returnsErrorOnReject: true,
			allow: func(source transitionSource, strict bool) bool {
				return source.state == model.LeaseActive && !strict
			},
			run: func(store *Store, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.CompleteWithOptions(current.ID, now, TransitionOptions{})
				return updated, err == nil, err
			},
		},
		{
			name: "complete_with_evidence", operation: "complete", target: model.LeaseReleased, stateChanging: true, returnsErrorOnReject: true,
			allow: func(source transitionSource, _ bool) bool { return source.state == model.LeaseActive },
			run: func(store *Store, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.CompleteWithOptions(current.ID, now, TransitionOptions{RequireEvidence: true, Evidence: &evidence})
				return updated, err == nil, err
			},
		},
		{
			name: "abort", operation: "abort", target: model.LeaseFailed, stateChanging: true, returnsErrorOnReject: true,
			allow: liveWithoutEvidenceAllowed,
			run: func(store *Store, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.AbortWithOptions(current.ID, now, TransitionOptions{})
				return updated, err == nil, err
			},
		},
		{
			name: "abort_with_evidence", operation: "abort", target: model.LeaseFailed, stateChanging: true, returnsErrorOnReject: true,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(store *Store, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.AbortWithOptions(current.ID, now, TransitionOptions{RequireEvidence: true, Evidence: &evidence})
				return updated, err == nil, err
			},
		},
		{
			name: "unreserve", operation: "unreserve", target: model.LeaseFailed, stateChanging: true, returnsErrorOnReject: true,
			allow: func(source transitionSource, strict bool) bool {
				return source.state == model.LeasePending && (!strict || !sourceNeedsTerminalEvidence(source))
			},
			run: func(store *Store, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.UnreserveWithOptions(current.ID, now, TransitionOptions{})
				return updated, err == nil, err
			},
		},
		{
			name: "unreserve_with_evidence", operation: "unreserve", target: model.LeaseFailed, stateChanging: true, returnsErrorOnReject: true,
			allow: func(source transitionSource, _ bool) bool { return source.state == model.LeasePending },
			run: func(store *Store, current model.Lease, now int64, evidence TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.UnreserveWithOptions(current.ID, now, TransitionOptions{RequireEvidence: true, Evidence: &evidence})
				return updated, err == nil, err
			},
		},
		{
			name: "mark_active", stateChanging: false, returnsErrorOnReject: true,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(store *Store, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				updated, _, err := store.MarkActiveWithOptions(current.ID, now, TransitionOptions{})
				return updated, err == nil, err
			},
		},
		{
			name: "bind", stateChanging: false, returnsErrorOnReject: true,
			allow: func(source transitionSource, _ bool) bool { return liveTransitionSource(source) },
			run: func(store *Store, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				podUID := current.PodUID
				if podUID == "" {
					podUID = "uid-bound-" + current.ID
				}
				updated, _, err := store.BindWithOptions(current.ID, now, BindOptions{PodUID: podUID})
				return updated, err == nil, err
			},
		},
		{
			name: "reclaim", operation: "reclaim", target: model.LeaseExpired, stateChanging: true, returnsErrorOnReject: false,
			allow: reclaimAllowed,
			run: func(store *Store, current model.Lease, now int64, _ TerminalEvidence) (model.Lease, bool, error) {
				reclaimed, err := store.Reclaim(now, 1000)
				for _, expired := range reclaimed {
					if expired.ID == current.ID {
						return expired, true, err
					}
				}
				return model.Lease{}, false, err
			},
		},
	}
}

func TestStoreTransitionHistoryMatrix(t *testing.T) {
	now := int64(5000)
	for _, policy := range transitionPolicies {
		for _, source := range transitionSources {
			for _, operation := range storeOperationCases() {
				name := policy.name + "/" + source.name + "/" + operation.name
				t.Run(name, func(t *testing.T) {
					store, initial := seedStoreSource(t, policy.strict, source)
					beforeHistory := cloneTransitionHistoryForTest(initial.TransitionHistory)
					beforeRevision := store.Revision()
					evidence := transitionEvidenceForLease(initial, now)
					wantApplied := operation.allow(source, policy.strict)

					updated, applied, err := operation.run(store, initial, now, evidence)
					if applied != wantApplied {
						t.Fatalf("applied = %v, want %v (updated=%+v err=%v)", applied, wantApplied, updated, err)
					}
					if wantApplied {
						if err != nil {
							t.Fatalf("unexpected error on success: %v", err)
						}
					} else if operation.returnsErrorOnReject {
						if err == nil {
							t.Fatal("rejected transition returned nil error")
						}
						if store.Revision() != beforeRevision {
							t.Fatalf("rejected transition changed revision %d -> %d", beforeRevision, store.Revision())
						}
					} else {
						if err != nil {
							t.Fatalf("unexpected error on skipped transition: %v", err)
						}
						if store.Revision() != beforeRevision {
							t.Fatalf("skipped transition changed revision %d -> %d", beforeRevision, store.Revision())
						}
					}

					final, ok := store.Manager().Get(initial.ID)
					if !ok {
						t.Fatalf("lease %s disappeared", initial.ID)
					}
					if wantApplied && operation.stateChanging {
						if final.State != operation.target {
							t.Fatalf("final state = %q, want %q", final.State, operation.target)
						}
						if len(final.TransitionHistory) != len(beforeHistory)+1 {
							t.Fatalf("history length = %d, want %d: %+v", len(final.TransitionHistory), len(beforeHistory)+1, final.TransitionHistory)
						}
						wantTransition := model.LeaseTransition{
							Sequence:  len(beforeHistory) + 1,
							FromState: initial.State,
							ToState:   operation.target,
							Operation: operation.operation,
							AtMillis:  now,
						}
						if got := final.TransitionHistory[len(final.TransitionHistory)-1]; got != wantTransition {
							t.Fatalf("last transition = %+v, want %+v", got, wantTransition)
						}
					} else {
						if final.State != initial.State {
							t.Fatalf("unchanged transition moved state %q -> %q", initial.State, final.State)
						}
						if !reflect.DeepEqual(final.TransitionHistory, beforeHistory) {
							t.Fatalf("history changed without state change: %+v -> %+v", beforeHistory, final.TransitionHistory)
						}
					}
					if updated.ID != "" {
						if updated.State != final.State || !reflect.DeepEqual(updated.TransitionHistory, final.TransitionHistory) {
							t.Fatalf("returned lease = %+v, want state %q history %+v", updated, final.State, final.TransitionHistory)
						}
					}
					if err := model.ValidateLeaseTransitionHistory(final); err != nil {
						t.Fatalf("final history invalid: %v", err)
					}
					if wantApplied {
						snap, err := store.Snapshot()
						if err != nil {
							t.Fatalf("snapshot after success: %v", err)
						}
						var persisted model.Lease
						found := false
						for _, candidate := range snap.Leases {
							if candidate.ID == initial.ID {
								persisted = candidate
								found = true
								break
							}
						}
						if !found || persisted.State != final.State || !reflect.DeepEqual(persisted.TransitionHistory, final.TransitionHistory) {
							t.Fatalf("persisted lease = %+v found=%v, want state %q history %+v", persisted, found, final.State, final.TransitionHistory)
						}
					}
				})
			}
		}
	}
}

func TestStoreReachableStatesAndTerminalAbsorption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := activeTestCard()
	placement := activeTestPlacement()

	pendingPod := model.Pod{ID: "pod-pending", PodUID: "uid-pending", Slices: 1, MemoryMiB: 1024}
	pending, err := store.Reserve(pendingPod, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	activePod := model.Pod{ID: "pod-active", PodUID: "uid-active", Slices: 1, MemoryMiB: 1024}
	active, err := store.Admit(activePod, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	releasedPod := model.Pod{ID: "pod-released", PodUID: "uid-released", Slices: 1, MemoryMiB: 1024}
	releasedBase, err := store.Admit(releasedPod, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	released, err := store.Complete(releasedBase.ID, 1200)
	if err != nil {
		t.Fatal(err)
	}
	failedPod := model.Pod{ID: "pod-failed", Slices: 1, MemoryMiB: 1024}
	failedBase, err := store.Reserve(failedPod, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := store.Abort(failedBase.ID, 1200)
	if err != nil {
		t.Fatal(err)
	}
	expiredPod := model.Pod{ID: "pod-expired", Slices: 1, MemoryMiB: 1024}
	expiredBase, err := store.Reserve(expiredPod, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MarkActive(active.ID, 1900); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := store.Reclaim(2000, 500)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != expiredBase.ID {
		t.Fatalf("reclaim = %+v err=%v, want only %s", reclaimed, err, expiredBase.ID)
	}
	expired := reclaimed[0]

	for _, want := range []struct {
		lease model.Lease
		state model.LeaseState
	}{
		{pending, model.LeasePending},
		{active, model.LeaseActive},
		{released, model.LeaseReleased},
		{expired, model.LeaseExpired},
		{failed, model.LeaseFailed},
	} {
		got, ok := store.Manager().Get(want.lease.ID)
		if !ok || got.State != want.state {
			t.Fatalf("lease %s = %+v ok=%v, want state %s", want.lease.ID, got, ok, want.state)
		}
		if len(got.TransitionHistory) == 0 {
			t.Fatalf("lease %s reached %s without transition history", want.lease.ID, want.state)
		}
		if err := model.ValidateLeaseTransitionHistory(got); err != nil {
			t.Fatalf("lease %s history invalid: %v", want.lease.ID, err)
		}
	}

	for _, terminal := range []model.Lease{released, expired, failed} {
		beforeHistory := cloneTransitionHistoryForTest(terminal.TransitionHistory)
		now := int64(9000)
		if _, err := store.MarkActive(active.ID, now); err != nil {
			t.Fatal(err)
		}
		beforeRevision := store.Revision()
		if _, err := store.Activate(terminal.ID, now); err == nil {
			t.Fatalf("Store.Activate accepted terminal lease %s", terminal.ID)
		}
		if _, err := store.Complete(terminal.ID, now); err == nil {
			t.Fatalf("Store.Complete accepted terminal lease %s", terminal.ID)
		}
		if _, err := store.Abort(terminal.ID, now); err == nil {
			t.Fatalf("Store.Abort accepted terminal lease %s", terminal.ID)
		}
		if _, err := store.Unreserve(terminal.ID, now); err == nil {
			t.Fatalf("Store.Unreserve accepted terminal lease %s", terminal.ID)
		}
		if _, err := store.MarkActive(terminal.ID, now); err == nil {
			t.Fatalf("Store.MarkActive accepted terminal lease %s", terminal.ID)
		}
		if _, _, err := store.BindWithOptions(terminal.ID, now, BindOptions{PodUID: "uid-new"}); err == nil {
			t.Fatalf("Store.Bind accepted terminal lease %s", terminal.ID)
		}
		if reclaimed, err := store.Reclaim(now, 1000); err != nil || len(reclaimed) != 0 {
			t.Fatalf("Store.Reclaim terminal = %+v err=%v, want none", reclaimed, err)
		}

		manager := store.Manager()
		if _, ok := manager.Activate(terminal.ID, now); ok {
			t.Fatalf("Manager.Activate accepted terminal lease %s", terminal.ID)
		}
		if _, ok := manager.ActivateAll([]string{terminal.ID}, now); ok {
			t.Fatalf("Manager.ActivateAll accepted terminal lease %s", terminal.ID)
		}
		if _, ok := manager.Release(terminal.ID, model.LeaseReleased, now); ok {
			t.Fatalf("Manager.Release accepted terminal lease %s", terminal.ID)
		}
		if _, err := manager.ReleaseWithEvidence(terminal.ID, model.LeaseFailed, now, transitionEvidenceForLease(terminal, now)); err == nil {
			t.Fatalf("Manager.ReleaseWithEvidence accepted terminal lease %s", terminal.ID)
		}
		if _, ok := manager.Claim(terminal.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseFailed, now); ok {
			t.Fatalf("Manager.Claim accepted terminal lease %s", terminal.ID)
		}
		if _, err := manager.ClaimWithEvidence(terminal.ID, []model.LeaseState{model.LeasePending, model.LeaseActive}, model.LeaseFailed, now, transitionEvidenceForLease(terminal, now)); err == nil {
			t.Fatalf("Manager.ClaimWithEvidence accepted terminal lease %s", terminal.ID)
		}
		if reclaimed := manager.Reclaim(now, 1000); len(reclaimed) != 0 {
			t.Fatalf("Manager.Reclaim accepted terminal lease %s: %+v", terminal.ID, reclaimed)
		}
		if manager.MarkActive(terminal.ID, now) {
			t.Fatalf("Manager.MarkActive accepted terminal lease %s", terminal.ID)
		}

		got, ok := store.Manager().Get(terminal.ID)
		if !ok || got.State != terminal.State {
			t.Fatalf("terminal lease %s changed: %+v ok=%v", terminal.ID, got, ok)
		}
		if !reflect.DeepEqual(got.TransitionHistory, beforeHistory) {
			t.Fatalf("terminal lease %s history changed: %+v -> %+v", terminal.ID, beforeHistory, got.TransitionHistory)
		}
		if store.Revision() != beforeRevision {
			t.Fatalf("rejected store transitions changed revision %d -> %d", beforeRevision, store.Revision())
		}
	}
}
