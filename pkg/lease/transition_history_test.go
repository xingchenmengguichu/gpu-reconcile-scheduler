package lease

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func assertTransitionHistory(t *testing.T, got, want []model.LeaseTransition) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("transition history = %+v, want %+v", got, want)
	}
}

func cloneLeaseForTest(l model.Lease) model.Lease {
	l.TransitionHistory = cloneTransitionHistoryForTest(l.TransitionHistory)
	return l
}

func completedStoreLease(t *testing.T) model.Lease {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	reserved, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-base", Slices: 1, MemoryMiB: 1024},
		activeTestPlacement(), activeTestCard(), 1000,
		CreateOptions{RequestID: "base-reserve"},
	)
	if err != nil {
		t.Fatal(err)
	}
	bound, _, err := store.BindWithOptions(reserved.ID, 1100, BindOptions{PodUID: "uid-base", RequestID: "base-bind"})
	if err != nil {
		t.Fatal(err)
	}
	activated, _, err := store.ActivateWithOptions(bound.ID, 1200, TransitionOptions{RequestID: "base-activate"})
	if err != nil {
		t.Fatal(err)
	}
	completed, _, err := store.CompleteWithOptions(activated.ID, 1300, TransitionOptions{RequestID: "base-complete"})
	if err != nil {
		t.Fatal(err)
	}
	return completed
}

func TestStoreTransitionChains(t *testing.T) {
	t.Run("full reserve bind activate complete", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := OpenActiveStore(path)
		if err != nil {
			t.Fatal(err)
		}
		pod := model.Pod{ID: "pod-full", Slices: 1, MemoryMiB: 1024}
		reserved, replayed, err := store.ReserveWithOptions(
			pod, activeTestPlacement(), activeTestCard(), 1000,
			CreateOptions{RequestID: "create-reserve"},
		)
		if err != nil || replayed {
			t.Fatalf("reserve = %+v replayed=%v err=%v", reserved, replayed, err)
		}
		assertTransitionHistory(t, reserved.TransitionHistory, []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "create-reserve"},
		})

		bound, replayed, err := store.BindWithOptions(reserved.ID, 1100, BindOptions{PodUID: "uid-full", RequestID: "bind-full"})
		if err != nil || replayed || bound.PodBoundMillis != 1100 {
			t.Fatalf("bind = %+v replayed=%v err=%v", bound, replayed, err)
		}
		assertTransitionHistory(t, bound.TransitionHistory, reserved.TransitionHistory)

		heartbeatPending, _, err := store.MarkActiveWithOptions(bound.ID, 1150, TransitionOptions{RequestID: "heartbeat-pending"})
		if err != nil {
			t.Fatal(err)
		}
		assertTransitionHistory(t, heartbeatPending.TransitionHistory, reserved.TransitionHistory)

		activated, replayed, err := store.ActivateWithOptions(bound.ID, 1200, TransitionOptions{RequestID: "activate-full"})
		if err != nil || replayed || activated.State != model.LeaseActive {
			t.Fatalf("activate = %+v replayed=%v err=%v", activated, replayed, err)
		}
		assertTransitionHistory(t, activated.TransitionHistory, []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "create-reserve"},
			{Sequence: 2, FromState: model.LeasePending, ToState: model.LeaseActive, Operation: "activate", AtMillis: 1200, RequestID: "activate-full"},
		})

		heartbeatActive, _, err := store.MarkActiveWithOptions(activated.ID, 1250, TransitionOptions{RequestID: "heartbeat-active"})
		if err != nil {
			t.Fatal(err)
		}
		assertTransitionHistory(t, heartbeatActive.TransitionHistory, activated.TransitionHistory)

		evidence := transitionEvidenceForLease(activated, 1300)
		completed, replayed, err := store.CompleteWithOptions(activated.ID, 1300, TransitionOptions{
			RequestID: "complete-full", RequireEvidence: true, Evidence: &evidence,
		})
		if err != nil || replayed || completed.State != model.LeaseReleased || completed.EndMillis != 1300 {
			t.Fatalf("complete = %+v replayed=%v err=%v", completed, replayed, err)
		}
		want := []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "create-reserve"},
			{Sequence: 2, FromState: model.LeasePending, ToState: model.LeaseActive, Operation: "activate", AtMillis: 1200, RequestID: "activate-full"},
			{Sequence: 3, FromState: model.LeaseActive, ToState: model.LeaseReleased, Operation: "complete", AtMillis: 1300, RequestID: "complete-full"},
		}
		assertTransitionHistory(t, completed.TransitionHistory, want)
		if err := model.ValidateLeaseTransitionHistory(completed); err != nil {
			t.Fatalf("completed history invalid: %v", err)
		}

		reopened, err := OpenActiveStore(path)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := reopened.Manager().Get(reserved.ID)
		if !ok || got.State != model.LeaseReleased {
			t.Fatalf("reopened lease = %+v ok=%v", got, ok)
		}
		assertTransitionHistory(t, got.TransitionHistory, want)
	})

	t.Run("pending to failed through unreserve", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := OpenActiveStore(path)
		if err != nil {
			t.Fatal(err)
		}
		reserved, _, err := store.ReserveWithOptions(
			model.Pod{ID: "pod-unreserve", Slices: 1, MemoryMiB: 1024},
			activeTestPlacement(), activeTestCard(), 1000,
			CreateOptions{RequestID: "create-unreserve"},
		)
		if err != nil {
			t.Fatal(err)
		}
		failed, replayed, err := store.UnreserveWithOptions(reserved.ID, 2000, TransitionOptions{RequestID: "unreserve-pending"})
		if err != nil || replayed || failed.State != model.LeaseFailed || failed.EndMillis != 2000 {
			t.Fatalf("unreserve = %+v replayed=%v err=%v", failed, replayed, err)
		}
		assertTransitionHistory(t, failed.TransitionHistory, []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "create-unreserve"},
			{Sequence: 2, FromState: model.LeasePending, ToState: model.LeaseFailed, Operation: "unreserve", AtMillis: 2000, RequestID: "unreserve-pending"},
		})
	})

	t.Run("pending to expired through reclaim", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := OpenActiveStore(path)
		if err != nil {
			t.Fatal(err)
		}
		reserved, _, err := store.ReserveWithOptions(
			model.Pod{ID: "pod-expire", Slices: 1, MemoryMiB: 1024},
			activeTestPlacement(), activeTestCard(), 1000,
			CreateOptions{RequestID: "create-expire"},
		)
		if err != nil {
			t.Fatal(err)
		}
		reclaimed, err := store.Reclaim(3000, 1000)
		if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != reserved.ID {
			t.Fatalf("reclaim = %+v err=%v", reclaimed, err)
		}
		assertTransitionHistory(t, reclaimed[0].TransitionHistory, []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "create-expire"},
			{Sequence: 2, FromState: model.LeasePending, ToState: model.LeaseExpired, Operation: "reclaim", AtMillis: 3000},
		})
	})

	t.Run("legacy active to expired through reclaim", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		active, err := store.Admit(
			model.Pod{ID: "pod-legacy-active", PodUID: "uid-legacy-active", Slices: 1, MemoryMiB: 1024},
			activeTestPlacement(), activeTestCard(), 1000,
		)
		if err != nil {
			t.Fatal(err)
		}
		reclaimed, err := store.Reclaim(5000, 1000)
		if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != active.ID {
			t.Fatalf("reclaim = %+v err=%v", reclaimed, err)
		}
		assertTransitionHistory(t, reclaimed[0].TransitionHistory, []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeaseActive, Operation: "admit", AtMillis: 1000},
			{Sequence: 2, FromState: model.LeaseActive, ToState: model.LeaseExpired, Operation: "reclaim", AtMillis: 5000},
		})
	})

	t.Run("pending to released only through generic manager release", func(t *testing.T) {
		// Store.Complete accepts only active leases; pending->released is
		// reachable only through the generic Manager.Release helper, which
		// records operation "release".
		manager := New()
		reserved := manager.Reserve(model.Pod{ID: "pod-pending-release", Slices: 1, MemoryMiB: 1024}, activeTestPlacement(), 1000)
		released, ok := manager.Release(reserved.ID, model.LeaseReleased, 2000)
		if !ok || released.State != model.LeaseReleased || released.EndMillis != 2000 {
			t.Fatalf("manager release = %+v ok=%v", released, ok)
		}
		assertTransitionHistory(t, released.TransitionHistory, []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000},
			{Sequence: 2, FromState: model.LeasePending, ToState: model.LeaseReleased, Operation: "release", AtMillis: 2000},
		})
	})

	t.Run("direct admit to complete", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		admitted, replayed, err := store.AdmitWithOptions(
			model.Pod{ID: "pod-admit", Slices: 1, MemoryMiB: 1024},
			activeTestPlacement(), activeTestCard(), 1000,
			CreateOptions{RequestID: "create-admit"},
		)
		if err != nil || replayed {
			t.Fatalf("admit = %+v replayed=%v err=%v", admitted, replayed, err)
		}
		completed, replayed, err := store.CompleteWithOptions(admitted.ID, 2000, TransitionOptions{RequestID: "complete-admit"})
		if err != nil || replayed || completed.State != model.LeaseReleased {
			t.Fatalf("complete = %+v replayed=%v err=%v", completed, replayed, err)
		}
		assertTransitionHistory(t, completed.TransitionHistory, []model.LeaseTransition{
			{Sequence: 1, ToState: model.LeaseActive, Operation: "admit", AtMillis: 1000, RequestID: "create-admit"},
			{Sequence: 2, FromState: model.LeaseActive, ToState: model.LeaseReleased, Operation: "complete", AtMillis: 2000, RequestID: "complete-admit"},
		})
	})
}

func TestTransitionHistoryLegacyJournalSuffix(t *testing.T) {
	legacyActive := model.Lease{
		ID: "lease-1", PodID: "pod-legacy-active", PodUID: "uid-legacy-active",
		Placement: activeTestPlacement(), State: model.LeaseActive,
		StartMillis: 1000, ActivationMillis: 1000, PodBoundMillis: 1000, LastActiveMillis: 1000,
		Slices: 1, MemoryMiB: 1024, CreateKind: "admit",
	}
	legacyPending := model.Lease{
		ID: "lease-2", PodID: "pod-legacy-pending",
		Placement: activeTestPlacement(), State: model.LeasePending,
		StartMillis: 1000, LastActiveMillis: 1000, Slices: 1, MemoryMiB: 1024, CreateKind: "reserve",
	}
	if err := New().Restore([]model.Lease{legacyActive, legacyPending}); err != nil {
		t.Fatalf("legacy restore rejected empty history: %v", err)
	}
	if err := NewActive().Restore([]model.Lease{legacyActive, legacyPending}); err != nil {
		t.Fatalf("active restore rejected legacy empty history: %v", err)
	}

	path := filepath.Join(t.TempDir(), "leases.json")
	data, err := json.Marshal(journalFile{
		Version: journalVersion, Revision: 1, NextSeq: 2,
		Leases: []model.Lease{legacyActive, legacyPending},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatalf("legacy journal with empty history rejected: %v", err)
	}
	for _, id := range []string{legacyActive.ID, legacyPending.ID} {
		got, ok := store.Manager().Get(id)
		if !ok || len(got.TransitionHistory) != 0 {
			t.Fatalf("legacy lease %s = %+v ok=%v, want empty history", id, got, ok)
		}
	}

	completed, _, err := store.CompleteWithOptions(legacyActive.ID, 2000, TransitionOptions{RequestID: "complete-legacy"})
	if err != nil {
		t.Fatal(err)
	}
	assertTransitionHistory(t, completed.TransitionHistory, []model.LeaseTransition{
		{Sequence: 1, FromState: model.LeaseActive, ToState: model.LeaseReleased, Operation: "complete", AtMillis: 2000, RequestID: "complete-legacy"},
	})

	activated, _, err := store.ActivateWithOptions(legacyPending.ID, 2100, TransitionOptions{RequestID: "activate-legacy"})
	if err != nil {
		t.Fatal(err)
	}
	assertTransitionHistory(t, activated.TransitionHistory, []model.LeaseTransition{
		{Sequence: 1, FromState: model.LeasePending, ToState: model.LeaseActive, Operation: "activate", AtMillis: 2100, RequestID: "activate-legacy"},
	})

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen journal with legacy suffix: %v", err)
	}
	gotActive, ok := reopened.Manager().Get(legacyActive.ID)
	if !ok || len(gotActive.TransitionHistory) != 1 || gotActive.TransitionHistory[0].FromState != model.LeaseActive {
		t.Fatalf("reopened legacy active suffix = %+v ok=%v", gotActive, ok)
	}
	gotPending, ok := reopened.Manager().Get(legacyPending.ID)
	if !ok || len(gotPending.TransitionHistory) != 1 || gotPending.TransitionHistory[0].FromState != model.LeasePending {
		t.Fatalf("reopened legacy pending suffix = %+v ok=%v", gotPending, ok)
	}

	completedAfterSuffix, _, err := reopened.CompleteWithOptions(legacyPending.ID, 2200, TransitionOptions{RequestID: "complete-after-legacy"})
	if err != nil {
		t.Fatal(err)
	}
	assertTransitionHistory(t, completedAfterSuffix.TransitionHistory, []model.LeaseTransition{
		{Sequence: 1, FromState: model.LeasePending, ToState: model.LeaseActive, Operation: "activate", AtMillis: 2100, RequestID: "activate-legacy"},
		{Sequence: 2, FromState: model.LeaseActive, ToState: model.LeaseReleased, Operation: "complete", AtMillis: 2200, RequestID: "complete-after-legacy"},
	})
}

func TestRestoreAcceptsValidHistoryAndRejectsCorruptHistory(t *testing.T) {
	base := completedStoreLease(t)
	if err := New().Restore([]model.Lease{cloneLeaseForTest(base)}); err != nil {
		t.Fatalf("valid completed history rejected: %v", err)
	}
	if err := NewActive().Restore([]model.Lease{cloneLeaseForTest(base)}); err != nil {
		t.Fatalf("active restore rejected valid completed history: %v", err)
	}

	validLeases := []struct {
		name  string
		lease model.Lease
	}{
		{
			name: "empty history active",
			lease: model.Lease{
				ID: "lease-101", PodID: "pod-empty-active", PodUID: "uid-empty-active",
				Placement: activeTestPlacement(), State: model.LeaseActive,
				StartMillis: 1000, ActivationMillis: 1000, PodBoundMillis: 1000, LastActiveMillis: 1000,
				Slices: 1, MemoryMiB: 1024,
			},
		},
		{
			name: "creation pending",
			lease: model.Lease{
				ID: "lease-102", PodID: "pod-creation-pending",
				Placement: activeTestPlacement(), State: model.LeasePending,
				StartMillis: 1000, LastActiveMillis: 1000, Slices: 1, MemoryMiB: 1024,
				TransitionHistory: []model.LeaseTransition{
					{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "create-pending"},
				},
			},
		},
		{
			name: "creation active",
			lease: model.Lease{
				ID: "lease-103", PodID: "pod-creation-active", PodUID: "uid-creation-active",
				Placement: activeTestPlacement(), State: model.LeaseActive,
				StartMillis: 1000, ActivationMillis: 1000, PodBoundMillis: 1000, LastActiveMillis: 1000,
				Slices: 1, MemoryMiB: 1024,
				TransitionHistory: []model.LeaseTransition{
					{Sequence: 1, ToState: model.LeaseActive, Operation: "admit", AtMillis: 1000},
				},
			},
		},
		{
			name: "legacy active suffix",
			lease: model.Lease{
				ID: "lease-104", PodID: "pod-suffix-active", PodUID: "uid-suffix-active",
				Placement: activeTestPlacement(), State: model.LeaseActive,
				StartMillis: 1000, ActivationMillis: 1000, PodBoundMillis: 1000, LastActiveMillis: 1000,
				Slices: 1, MemoryMiB: 1024,
				TransitionHistory: []model.LeaseTransition{
					{Sequence: 1, FromState: model.LeasePending, ToState: model.LeaseActive, Operation: "activate", AtMillis: 1000},
				},
			},
		},
		{
			name: "legacy expired suffix",
			lease: model.Lease{
				ID: "lease-105", PodID: "pod-suffix-expired",
				Placement: activeTestPlacement(), State: model.LeaseExpired,
				StartMillis: 1000, LastActiveMillis: 1000, EndMillis: 2000, Slices: 1, MemoryMiB: 1024,
				TransitionHistory: []model.LeaseTransition{
					{Sequence: 1, FromState: model.LeaseActive, ToState: model.LeaseExpired, Operation: "reclaim", AtMillis: 2000},
				},
			},
		},
	}
	for _, leaf := range validLeases {
		t.Run("valid_"+leaf.name, func(t *testing.T) {
			if err := model.ValidateLeaseTransitionHistory(leaf.lease); err != nil {
				t.Fatalf("valid history rejected: %v", err)
			}
			if err := New().Restore([]model.Lease{cloneLeaseForTest(leaf.lease)}); err != nil {
				t.Fatalf("legacy restore rejected valid history: %v", err)
			}
			if err := NewActive().Restore([]model.Lease{cloneLeaseForTest(leaf.lease)}); err != nil {
				t.Fatalf("active restore rejected valid history: %v", err)
			}
		})
	}

	corruptCases := []struct {
		name   string
		mutate func(*model.Lease)
	}{
		{
			name: "truncated terminal record",
			mutate: func(l *model.Lease) {
				l.TransitionHistory = l.TransitionHistory[:len(l.TransitionHistory)-1]
			},
		},
		{
			name: "final state mismatch",
			mutate: func(l *model.Lease) {
				l.State = model.LeaseExpired
			},
		},
		{
			name: "sequence gap",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[1].Sequence = 3
			},
		},
		{
			name: "sequence does not start at one",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[0].Sequence = 2
			},
		},
		{
			name: "non-contiguous from state",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[2].FromState = model.LeasePending
			},
		},
		{
			name: "unknown to state",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[1].ToState = model.LeaseState("paused")
			},
		},
		{
			name: "unknown from state",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[1].FromState = model.LeaseState("paused")
			},
		},
		{
			name: "unknown final state",
			mutate: func(l *model.Lease) {
				l.State = model.LeaseState("paused")
			},
		},
		{
			name: "unknown operation",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[2].Operation = "finalize"
			},
		},
		{
			name: "empty operation",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[2].Operation = ""
			},
		},
		{
			name: "operation does not match transition",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[1].Operation = "complete"
			},
		},
		{
			name: "creation operation mismatch",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[0].Operation = "admit"
			},
		},
		{
			name: "empty from state after first",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[2].FromState = ""
			},
		},
		{
			name: "creation ends terminal",
			mutate: func(l *model.Lease) {
				l.TransitionHistory = []model.LeaseTransition{
					{Sequence: 1, ToState: model.LeaseReleased, Operation: "reserve", AtMillis: 1000},
				}
				l.State = model.LeaseReleased
			},
		},
		{
			name: "first from state is terminal",
			mutate: func(l *model.Lease) {
				l.TransitionHistory = []model.LeaseTransition{
					{Sequence: 1, FromState: model.LeaseReleased, ToState: model.LeaseFailed, Operation: "claim", AtMillis: 1300},
				}
				l.State = model.LeaseFailed
			},
		},
		{
			name: "transition after terminal",
			mutate: func(l *model.Lease) {
				l.TransitionHistory = []model.LeaseTransition{
					{Sequence: 1, ToState: model.LeaseActive, Operation: "admit", AtMillis: 1000},
					{Sequence: 2, FromState: model.LeaseActive, ToState: model.LeaseReleased, Operation: "complete", AtMillis: 1200},
					{Sequence: 3, FromState: model.LeaseReleased, ToState: model.LeaseFailed, Operation: "abort", AtMillis: 1300},
				}
				l.State = model.LeaseFailed
			},
		},
		{
			name: "too many records",
			mutate: func(l *model.Lease) {
				l.TransitionHistory = append(l.TransitionHistory, model.LeaseTransition{
					Sequence: 4, FromState: model.LeaseReleased, ToState: model.LeaseFailed, Operation: "release", AtMillis: 1300,
				})
				l.State = model.LeaseFailed
			},
		},
		{
			name: "timestamp before start",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[0].AtMillis = 900
			},
		},
		{
			name: "timestamp regression",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[2].AtMillis = 1100
			},
		},
		{
			name: "state does not change",
			mutate: func(l *model.Lease) {
				l.TransitionHistory[1].FromState = model.LeaseActive
				l.TransitionHistory[1].ToState = model.LeaseActive
			},
		},
	}
	for _, tc := range corruptCases {
		t.Run("corrupt_"+tc.name, func(t *testing.T) {
			mutated := cloneLeaseForTest(base)
			tc.mutate(&mutated)
			if err := model.ValidateLeaseTransitionHistory(mutated); err == nil {
				t.Fatalf("corrupt history passed validator: %+v", mutated.TransitionHistory)
			}
			if err := New().Restore([]model.Lease{mutated}); err == nil {
				t.Fatalf("legacy Restore accepted corrupt history: %+v", mutated.TransitionHistory)
			}
			if err := NewActive().Restore([]model.Lease{cloneLeaseForTest(mutated)}); err == nil {
				t.Fatalf("active Restore accepted corrupt history: %+v", mutated.TransitionHistory)
			}
			data, err := json.Marshal(journalFile{Version: journalVersion, Revision: 1, NextSeq: 1, Leases: []model.Lease{mutated}})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "leases.json")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenStore(path); err == nil {
				t.Fatal("OpenStore accepted corrupt transition history")
			}
			if _, err := OpenActiveStore(path); err == nil {
				t.Fatal("OpenActiveStore accepted corrupt transition history")
			}
			after, err := os.ReadFile(path)
			if err != nil || !reflect.DeepEqual(after, data) {
				t.Fatalf("rejected open changed journal: err=%v", err)
			}
		})
	}
}

func TestTransitionHistoryReplayDoesNotAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenActiveStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-replay", Slices: 1, MemoryMiB: 1024}
	created, replayed, err := store.ReserveWithOptions(pod, activeTestPlacement(), activeTestCard(), 1000, CreateOptions{RequestID: "create-replay"})
	if err != nil || replayed {
		t.Fatalf("create = %+v replayed=%v err=%v", created, replayed, err)
	}
	revision := store.Revision()
	replayedCreate, replayed, err := store.ReserveWithOptions(pod, activeTestPlacement(), activeTestCard(), 1100, CreateOptions{RequestID: "create-replay"})
	if err != nil || !replayed || replayedCreate.ID != created.ID || store.Revision() != revision {
		t.Fatalf("create replay = %+v replayed=%v rev=%d err=%v", replayedCreate, replayed, store.Revision(), err)
	}
	assertTransitionHistory(t, replayedCreate.TransitionHistory, created.TransitionHistory)

	bound, replayed, err := store.BindWithOptions(created.ID, 1150, BindOptions{PodUID: "uid-replay", RequestID: "bind-replay"})
	if err != nil || replayed || store.Revision() != revision+1 {
		t.Fatalf("bind = %+v replayed=%v rev=%d err=%v", bound, replayed, store.Revision(), err)
	}
	bindRevision := store.Revision()
	assertTransitionHistory(t, bound.TransitionHistory, created.TransitionHistory)
	replayedBind, replayed, err := store.BindWithOptions(created.ID, 1160, BindOptions{PodUID: "uid-replay", RequestID: "bind-replay"})
	if err != nil || !replayed || store.Revision() != bindRevision {
		t.Fatalf("bind replay = %+v replayed=%v rev=%d err=%v", replayedBind, replayed, store.Revision(), err)
	}
	assertTransitionHistory(t, replayedBind.TransitionHistory, created.TransitionHistory)

	activated, replayed, err := store.ActivateWithOptions(created.ID, 1200, TransitionOptions{RequestID: "activate-replay"})
	if err != nil || replayed || activated.State != model.LeaseActive {
		t.Fatalf("activate = %+v replayed=%v err=%v", activated, replayed, err)
	}
	activateRevision := store.Revision()
	replayedActivate, replayed, err := store.ActivateWithOptions(created.ID, 1300, TransitionOptions{RequestID: "activate-replay"})
	if err != nil || !replayed || replayedActivate.LastActiveMillis != 1200 || store.Revision() != activateRevision {
		t.Fatalf("activate replay = %+v replayed=%v rev=%d err=%v", replayedActivate, replayed, store.Revision(), err)
	}
	assertTransitionHistory(t, replayedActivate.TransitionHistory, activated.TransitionHistory)

	evidence := transitionEvidenceForLease(activated, 1400)
	completed, replayed, err := store.CompleteWithOptions(activated.ID, 1400, TransitionOptions{
		RequestID: "complete-replay", RequireEvidence: true, Evidence: &evidence,
	})
	if err != nil || replayed || completed.State != model.LeaseReleased {
		t.Fatalf("complete = %+v replayed=%v err=%v", completed, replayed, err)
	}
	completeRevision := store.Revision()
	replayedEvidence := transitionEvidenceForLease(activated, 1400)
	replayedComplete, replayed, err := store.CompleteWithOptions(activated.ID, 1500, TransitionOptions{
		RequestID: "complete-replay", RequireEvidence: true, Evidence: &replayedEvidence,
	})
	if err != nil || !replayed || replayedComplete.EndMillis != 1400 || store.Revision() != completeRevision {
		t.Fatalf("complete replay = %+v replayed=%v rev=%d err=%v", replayedComplete, replayed, store.Revision(), err)
	}
	want := []model.LeaseTransition{
		{Sequence: 1, ToState: model.LeasePending, Operation: "reserve", AtMillis: 1000, RequestID: "create-replay"},
		{Sequence: 2, FromState: model.LeasePending, ToState: model.LeaseActive, Operation: "activate", AtMillis: 1200, RequestID: "activate-replay"},
		{Sequence: 3, FromState: model.LeaseActive, ToState: model.LeaseReleased, Operation: "complete", AtMillis: 1400, RequestID: "complete-replay"},
	}
	assertTransitionHistory(t, replayedComplete.TransitionHistory, want)
	stored, ok := store.Manager().Get(created.ID)
	if !ok {
		t.Fatal("replayed lease missing from manager")
	}
	assertTransitionHistory(t, stored.TransitionHistory, want)
}

func TestConcurrentTerminalTransitionsAppendOneHistoryRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	active, err := store.Admit(
		model.Pod{ID: "pod-concurrent", PodUID: "uid-concurrent", Slices: 1, MemoryMiB: 1024},
		activeTestPlacement(), activeTestCard(), 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 8
	type outcome struct {
		err error
	}
	results := make(chan outcome, workers)
	start := make(chan struct{})
	var waitGroup sync.WaitGroup
	for index := 0; index < workers; index++ {
		waitGroup.Add(1)
		go func(index int) {
			defer waitGroup.Done()
			<-start
			now := int64(2000 + index)
			requestID := "terminal-" + string(rune('a'+index))
			var err error
			if index%2 == 0 {
				_, _, err = store.CompleteWithOptions(active.ID, now, TransitionOptions{RequestID: requestID})
			} else {
				_, _, err = store.AbortWithOptions(active.ID, now, TransitionOptions{RequestID: requestID})
			}
			results <- outcome{err: err}
		}(index)
	}
	close(start)
	waitGroup.Wait()
	close(results)
	successes := 0
	for result := range results {
		if result.err == nil {
			successes++
			continue
		}
		if !errors.Is(result.err, ErrInvalidTransition) {
			t.Fatalf("losing terminal transition error = %v, want ErrInvalidTransition", result.err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful terminal transitions = %d, want 1", successes)
	}
	final, ok := store.Manager().Get(active.ID)
	if !ok {
		t.Fatal("lease missing after concurrent terminal transitions")
	}
	if final.State != model.LeaseReleased && final.State != model.LeaseFailed {
		t.Fatalf("final state = %q, want a terminal state", final.State)
	}
	if len(final.TransitionHistory) != 2 {
		t.Fatalf("history length = %d, want 2: %+v", len(final.TransitionHistory), final.TransitionHistory)
	}
	last := final.TransitionHistory[1]
	if last.FromState != model.LeaseActive || last.ToState != final.State ||
		(last.Operation != "complete" && last.Operation != "abort") {
		t.Fatalf("terminal transition = %+v, want one complete or abort from active to %s", last, final.State)
	}
	if err := model.ValidateLeaseTransitionHistory(final); err != nil {
		t.Fatalf("final history invalid: %v", err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen after concurrent terminal transitions: %v", err)
	}
	persisted, ok := reopened.Manager().Get(active.ID)
	if !ok || persisted.State != final.State {
		t.Fatalf("reopened lease = %+v ok=%v, want state %s", persisted, ok, final.State)
	}
	assertTransitionHistory(t, persisted.TransitionHistory, final.TransitionHistory)
}

func TestTransitionHistorySnapshotsAreCopied(t *testing.T) {
	manager := New()
	created := manager.Acquire(
		model.Pod{ID: "pod-copy", PodUID: "uid-copy", Slices: 1, MemoryMiB: 1024},
		activeTestPlacement(), 1000,
	)
	if len(created.TransitionHistory) != 1 {
		t.Fatalf("created history = %+v, want one creation record", created.TransitionHistory)
	}
	original := created.TransitionHistory[0]
	checkManager := func(label string) {
		t.Helper()
		got, ok := manager.Get(created.ID)
		if !ok || len(got.TransitionHistory) != 1 || got.TransitionHistory[0] != original {
			t.Fatalf("%s mutated internal history: %+v ok=%v", label, got.TransitionHistory, ok)
		}
	}

	created.TransitionHistory[0].Operation = "mutated"
	checkManager("created lease mutation")
	got, _ := manager.Get(created.ID)
	got.TransitionHistory[0].ToState = model.LeaseFailed
	checkManager("Get mutation")
	listed := manager.List()
	listed[0].TransitionHistory[0].Operation = "mutated"
	listed[0].TransitionHistory = append(listed[0].TransitionHistory, model.LeaseTransition{})
	checkManager("List mutation")
	live := manager.LiveLeases()
	live[0].TransitionHistory[0].Operation = "mutated"
	checkManager("LiveLeases mutation")
	snapshot := manager.Snapshot()
	snapshot[0].TransitionHistory[0].Operation = "mutated"
	checkManager("Snapshot mutation")

	restored := New()
	input, ok := manager.Get(created.ID)
	if !ok {
		t.Fatal("lease missing before restore")
	}
	if err := restored.Restore([]model.Lease{input}); err != nil {
		t.Fatal(err)
	}
	input.TransitionHistory[0].Operation = "mutated"
	restoredGot, ok := restored.Get(created.ID)
	if !ok || len(restoredGot.TransitionHistory) != 1 || restoredGot.TransitionHistory[0] != original {
		t.Fatalf("Restore retained input history slice: %+v ok=%v", restoredGot.TransitionHistory, ok)
	}
	restoredGot.TransitionHistory[0].Operation = "mutated"
	restoredAgain, _ := restored.Get(created.ID)
	if len(restoredAgain.TransitionHistory) != 1 || restoredAgain.TransitionHistory[0] != original {
		t.Fatalf("Get after Restore mutation = %+v, want %+v", restoredAgain.TransitionHistory, original)
	}

	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.Admit(
		model.Pod{ID: "pod-store-copy", PodUID: "uid-store-copy", Slices: 1, MemoryMiB: 1024},
		activeTestPlacement(), activeTestCard(), 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	storeOriginal := stored.TransitionHistory[0]
	checkStore := func(label string) {
		t.Helper()
		got, ok := store.Manager().Get(stored.ID)
		if !ok || len(got.TransitionHistory) != 1 || got.TransitionHistory[0] != storeOriginal {
			t.Fatalf("%s mutated store history: %+v ok=%v", label, got.TransitionHistory, ok)
		}
	}
	stored.TransitionHistory[0].Operation = "mutated"
	checkStore("admit return mutation")
	storeSnapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	storeSnapshot.Leases[0].TransitionHistory[0].Operation = "mutated"
	checkStore("Store.Snapshot mutation")
	storeLive, err := store.LiveLeases()
	if err != nil {
		t.Fatal(err)
	}
	storeLive[0].TransitionHistory[0].Operation = "mutated"
	checkStore("Store.LiveLeases mutation")
	storeGet, ok := store.Manager().Get(stored.ID)
	if !ok {
		t.Fatal("stored lease missing")
	}
	storeGet.TransitionHistory[0].Operation = "mutated"
	checkStore("Store.Manager.Get mutation")
	completed, _, err := store.CompleteWithOptions(stored.ID, 2000, TransitionOptions{RequestID: "complete-copy"})
	if err != nil {
		t.Fatalf("complete after copy mutations: %v", err)
	}
	if len(completed.TransitionHistory) != 2 || completed.TransitionHistory[1].Operation != "complete" {
		t.Fatalf("completed history = %+v, want creation plus complete", completed.TransitionHistory)
	}
}

func TestStoreSaveFailureRollsBackTransitionHistory(t *testing.T) {
	t.Run("complete rollback", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		admitted, err := store.Admit(
			model.Pod{ID: "pod-rollback-complete", PodUID: "uid-rollback-complete", Slices: 1, MemoryMiB: 1024},
			activeTestPlacement(), activeTestCard(), 1000,
		)
		if err != nil {
			t.Fatal(err)
		}
		before, ok := store.Manager().Get(admitted.ID)
		if !ok {
			t.Fatal("admitted lease missing")
		}
		beforeHistory := cloneTransitionHistoryForTest(before.TransitionHistory)
		beforeRevision := store.Revision()
		previous := journalRename
		journalRename = func(string, string) error { return errors.New("injected rename failure") }
		t.Cleanup(func() { journalRename = previous })

		if _, _, err := store.CompleteWithOptions(admitted.ID, 2000, TransitionOptions{RequestID: "complete-fail"}); err == nil {
			t.Fatal("complete with injected rename failure succeeded")
		} else if errors.Is(err, ErrCommitUncertain) {
			t.Fatalf("rename failure must not report commit uncertainty: %v", err)
		}
		got, ok := store.Manager().Get(admitted.ID)
		if !ok || got.State != model.LeaseActive || !reflect.DeepEqual(got.TransitionHistory, beforeHistory) {
			t.Fatalf("failed save did not roll back lease history: %+v ok=%v", got, ok)
		}
		if got.LastTransition != "" || got.LastTransitionRequestID != "" {
			t.Fatalf("failed save did not roll back transition metadata: %+v", got)
		}
		if store.Revision() != beforeRevision {
			t.Fatalf("failed save changed revision %d -> %d", beforeRevision, store.Revision())
		}
		journalRename = previous

		reopened, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		persisted, ok := reopened.Manager().Get(admitted.ID)
		if !ok || persisted.State != model.LeaseActive || !reflect.DeepEqual(persisted.TransitionHistory, beforeHistory) {
			t.Fatalf("journal after failed save = %+v ok=%v", persisted, ok)
		}
		completed, _, err := store.CompleteWithOptions(admitted.ID, 2000, TransitionOptions{RequestID: "complete-retry"})
		if err != nil || completed.State != model.LeaseReleased || len(completed.TransitionHistory) != 2 {
			t.Fatalf("retry after rollback = %+v err=%v", completed, err)
		}
	})

	t.Run("activate rollback", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "leases.json")
		store, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		reserved, err := store.Reserve(
			model.Pod{ID: "pod-rollback-activate", Slices: 1, MemoryMiB: 1024},
			activeTestPlacement(), activeTestCard(), 1000,
		)
		if err != nil {
			t.Fatal(err)
		}
		before, ok := store.Manager().Get(reserved.ID)
		if !ok {
			t.Fatal("reserved lease missing")
		}
		beforeHistory := cloneTransitionHistoryForTest(before.TransitionHistory)
		beforeRevision := store.Revision()
		previous := journalRename
		journalRename = func(string, string) error { return errors.New("injected rename failure") }
		t.Cleanup(func() { journalRename = previous })

		if _, _, err := store.ActivateWithOptions(reserved.ID, 2000, TransitionOptions{RequestID: "activate-fail"}); err == nil {
			t.Fatal("activate with injected rename failure succeeded")
		}
		got, ok := store.Manager().Get(reserved.ID)
		if !ok || got.State != model.LeasePending || !reflect.DeepEqual(got.TransitionHistory, beforeHistory) {
			t.Fatalf("failed activate save did not roll back history: %+v ok=%v", got, ok)
		}
		if store.Revision() != beforeRevision {
			t.Fatalf("failed activate changed revision %d -> %d", beforeRevision, store.Revision())
		}
		journalRename = previous

		reopened, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		persisted, ok := reopened.Manager().Get(reserved.ID)
		if !ok || persisted.State != model.LeasePending || !reflect.DeepEqual(persisted.TransitionHistory, beforeHistory) {
			t.Fatalf("journal after failed activate = %+v ok=%v", persisted, ok)
		}
		activated, _, err := store.ActivateWithOptions(reserved.ID, 2000, TransitionOptions{RequestID: "activate-retry"})
		if err != nil || activated.State != model.LeaseActive || len(activated.TransitionHistory) != 2 {
			t.Fatalf("activate retry after rollback = %+v err=%v", activated, err)
		}
	})
}

func TestActivateAllHistoryIsAllOrNothing(t *testing.T) {
	manager := New()
	pending := manager.Reserve(model.Pod{ID: "pod-group-pending", Slices: 1, MemoryMiB: 1024}, activeTestPlacement(), 1000)
	active := manager.Acquire(model.Pod{ID: "pod-group-active", Slices: 1, MemoryMiB: 1024}, activeTestPlacement(), 1000)
	pendingBefore := cloneTransitionHistoryForTest(pending.TransitionHistory)
	activeBefore := cloneTransitionHistoryForTest(active.TransitionHistory)

	if _, ok := manager.ActivateAll([]string{pending.ID, active.ID}, 2000); ok {
		t.Fatal("ActivateAll accepted a non-pending lease")
	}
	stillPending, _ := manager.Get(pending.ID)
	if stillPending.State != model.LeasePending || !reflect.DeepEqual(stillPending.TransitionHistory, pendingBefore) {
		t.Fatalf("failed ActivateAll mutated pending lease: %+v", stillPending)
	}
	stillActive, _ := manager.Get(active.ID)
	if stillActive.State != model.LeaseActive || !reflect.DeepEqual(stillActive.TransitionHistory, activeBefore) {
		t.Fatalf("failed ActivateAll mutated active lease: %+v", stillActive)
	}

	activated, ok := manager.ActivateAll([]string{pending.ID}, 2100)
	if !ok || len(activated) != 1 || activated[0].State != model.LeaseActive {
		t.Fatalf("ActivateAll = %+v ok=%v", activated, ok)
	}
	if len(activated[0].TransitionHistory) != len(pendingBefore)+1 ||
		activated[0].TransitionHistory[len(pendingBefore)].Operation != "activate" ||
		activated[0].TransitionHistory[len(pendingBefore)].FromState != model.LeasePending ||
		activated[0].TransitionHistory[len(pendingBefore)].AtMillis != 2100 {
		t.Fatalf("ActivateAll history = %+v, want appended activate at 2100", activated[0].TransitionHistory)
	}
}
