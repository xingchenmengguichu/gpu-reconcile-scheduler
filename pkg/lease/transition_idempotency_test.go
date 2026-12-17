package lease

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestTransitionRequestIDReplayCompleteAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	card := testCard()
	created, _, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{Caller: "a", RequestID: "create-1"})
	if err != nil {
		t.Fatal(err)
	}
	completed, replayed, err := store.CompleteWithOptions(created.ID, 1200, TransitionOptions{Caller: "a", RequestID: "complete-1"})
	if err != nil || replayed {
		t.Fatalf("complete = %+v replayed=%v err=%v", completed, replayed, err)
	}
	if completed.State != model.LeaseReleased || completed.LastTransition != "complete" || completed.LastTransitionRequestID != "complete-1" {
		t.Fatalf("completed lease = %+v", completed)
	}
	revision := store.Revision()
	if revision != 2 {
		t.Fatalf("revision after complete = %d, want 2", revision)
	}
	again, replayed, err := store.CompleteWithOptions(created.ID, 1300, TransitionOptions{Caller: "a", RequestID: "complete-1"})
	if err != nil || !replayed || again.State != model.LeaseReleased || again.EndMillis != 1200 {
		t.Fatalf("replay = %+v replayed=%v err=%v", again, replayed, err)
	}
	if store.Revision() != revision {
		t.Fatalf("replay changed revision to %d, want %d", store.Revision(), revision)
	}
	if _, _, err := store.CompleteWithOptions(created.ID, 1400, TransitionOptions{Caller: "b", RequestID: "complete-1"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("replay by another caller err = %v, want ErrForbidden", err)
	}
	if _, _, err := store.AbortWithOptions(created.ID, 1400, TransitionOptions{Caller: "a", RequestID: "complete-1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same request_id for different transition err = %v, want ErrConflict", err)
	}
	if _, _, err := store.CompleteWithOptions(created.ID, 1400, TransitionOptions{Caller: "a", RequestID: "complete-2"}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("new request_id on terminal lease err = %v, want ErrInvalidTransition", err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, replayed, err := reopened.CompleteWithOptions(created.ID, 1500, TransitionOptions{Caller: "a", RequestID: "complete-1"})
	if err != nil || !replayed || persisted.EndMillis != 1200 || reopened.Revision() != revision {
		t.Fatalf("replay after reopen = %+v replayed=%v rev=%d err=%v", persisted, replayed, reopened.Revision(), err)
	}
}

func TestTransitionReplayAcrossLifecycleAndClock(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 16, MemoryMiB: 16384}

	reserved, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, placement, card, 1000,
		CreateOptions{Caller: "a", RequestID: "create-pending"},
	)
	if err != nil {
		t.Fatal(err)
	}
	activated, replayed, err := store.ActivateWithOptions(reserved.ID, 1100, TransitionOptions{Caller: "a", RequestID: "activate-1"})
	if err != nil || replayed || activated.State != model.LeaseActive || activated.LastActiveMillis != 1100 {
		t.Fatalf("activate = %+v replayed=%v err=%v", activated, replayed, err)
	}
	revision := store.Revision()
	activatedAgain, replayed, err := store.ActivateWithOptions(reserved.ID, 1200, TransitionOptions{Caller: "a", RequestID: "activate-1"})
	if err != nil || !replayed || activatedAgain.LastActiveMillis != 1100 || store.Revision() != revision {
		t.Fatalf("activate replay = %+v replayed=%v rev=%d err=%v", activatedAgain, replayed, store.Revision(), err)
	}
	heartbeat, replayed, err := store.MarkActiveWithOptions(reserved.ID, 1200, TransitionOptions{Caller: "a", RequestID: "hb-1"})
	if err != nil || replayed || heartbeat.LastActiveMillis != 1200 {
		t.Fatalf("heartbeat = %+v replayed=%v err=%v", heartbeat, replayed, err)
	}
	heartbeatAgain, replayed, err := store.MarkActiveWithOptions(reserved.ID, 1300, TransitionOptions{Caller: "a", RequestID: "hb-1"})
	if err != nil || !replayed || heartbeatAgain.LastActiveMillis != 1200 {
		t.Fatalf("heartbeat replay = %+v replayed=%v err=%v", heartbeatAgain, replayed, err)
	}
	cleared, _, err := store.MarkActiveWithOptions(reserved.ID, 1400, TransitionOptions{Caller: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.LastTransition != "" || cleared.LastTransitionRequestID != "" || cleared.LastActiveMillis != 1400 {
		t.Fatalf("no-id heartbeat did not clear metadata: %+v", cleared)
	}
	if _, _, err := store.ActivateWithOptions(reserved.ID, 1500, TransitionOptions{Caller: "a", RequestID: "hb-1"}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("old heartbeat id after clear: err = %v, want ErrInvalidTransition", err)
	}

	// Activation and completion reject clocks that move behind activity.
	pending2, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-pending-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2000, CreateOptions{Caller: "a"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.MarkActiveWithOptions(pending2.ID, 2200, TransitionOptions{Caller: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ActivateWithOptions(pending2.ID, 2100, TransitionOptions{Caller: "a"}); !errors.Is(err, ErrClockRegression) {
		t.Fatalf("activate before last activity err = %v, want ErrClockRegression", err)
	}
	if _, _, err := store.ActivateWithOptions(pending2.ID, 2300, TransitionOptions{Caller: "a"}); err != nil {
		t.Fatalf("activate after activity: %v", err)
	}
	pending3, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-pending-3", Slices: 1, MemoryMiB: 1024}, placement, card, 3000, CreateOptions{Caller: "a", RequestID: "pend-3"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UnreserveWithOptions(pending3.ID, 3100, TransitionOptions{Caller: "a", RequestID: "unres-1"}); err != nil {
		t.Fatal(err)
	}
	unreservedAgain, replayed, err := store.UnreserveWithOptions(pending3.ID, 3200, TransitionOptions{Caller: "a", RequestID: "unres-1"})
	if err != nil || !replayed || unreservedAgain.State != model.LeaseFailed {
		t.Fatalf("unreserve replay = %+v replayed=%v err=%v", unreservedAgain, replayed, err)
	}
	if _, _, err := store.AbortWithOptions(pending3.ID, 3300, TransitionOptions{Caller: "a", RequestID: "unres-1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("abort with unreserve id err = %v, want ErrConflict", err)
	}

	active2, err := store.Admit(model.Pod{ID: "pod-active-2", Slices: 1, MemoryMiB: 1024}, placement, card, 4000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MarkActive(active2.ID, 4100); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CompleteWithOptions(active2.ID, 4050, TransitionOptions{RequestID: "complete-clock"}); !errors.Is(err, ErrClockRegression) {
		t.Fatalf("complete before last activity err = %v, want ErrClockRegression", err)
	}
	if _, _, err := store.CompleteWithOptions(active2.ID, 4200, TransitionOptions{RequestID: "complete-clock"}); err != nil {
		t.Fatalf("complete after activity: %v", err)
	}
	completedAgain, replayed, err := store.CompleteWithOptions(active2.ID, 4300, TransitionOptions{RequestID: "complete-clock"})
	if err != nil || !replayed || completedAgain.State != model.LeaseReleased {
		t.Fatalf("complete replay = %+v replayed=%v err=%v", completedAgain, replayed, err)
	}
	if _, _, err := store.AbortWithOptions(active2.ID, 4400, TransitionOptions{RequestID: "abort-1"}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("abort after complete err = %v, want ErrInvalidTransition", err)
	}
}

func TestConcurrentDuplicateCompleteReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	first, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := first.Admit(model.Pod{ID: "pod-concurrent", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, testCard(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		lease    model.Lease
		replayed bool
		err      error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, store := range []*Store{first, second} {
		wg.Add(1)
		go func(s *Store) {
			defer wg.Done()
			lease, replayed, err := s.CompleteWithOptions(created.ID, 2000, TransitionOptions{RequestID: "concurrent-complete"})
			results <- result{lease: lease, replayed: replayed, err: err}
		}(store)
	}
	wg.Wait()
	close(results)
	replays := 0
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent complete: %v", res.err)
		}
		if res.lease.State != model.LeaseReleased {
			t.Fatalf("concurrent complete lease = %+v", res.lease)
		}
		if res.replayed {
			replays++
		}
	}
	if replays != 1 {
		t.Fatalf("replayed count = %d, want 1", replays)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Revision() != 2 {
		t.Fatalf("revision = %d, want 2 (create + one transition)", reopened.Revision())
	}
	lease, ok := reopened.Manager().Get(created.ID)
	if !ok || lease.State != model.LeaseReleased || lease.LastTransitionRequestID != "concurrent-complete" {
		t.Fatalf("persisted lease = %+v ok=%v", lease, ok)
	}
}

func TestRestoreRejectsMalformedTransitionMetadata(t *testing.T) {
	manager := New()
	base := model.Lease{
		ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1000, LastActiveMillis: 1000,
	}
	bad := base
	bad.LastTransitionRequestID = "req-1"
	if err := manager.Restore([]model.Lease{bad}); err == nil {
		t.Fatal("Restore accepted request_id without transition kind")
	}
	bad = base
	bad.LastTransition = "unknown"
	if err := manager.Restore([]model.Lease{bad}); err == nil {
		t.Fatal("Restore accepted an unknown transition kind")
	}
}
