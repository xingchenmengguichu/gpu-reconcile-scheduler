package lease

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func testCard() model.Card {
	return model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
}

func TestStoreAdmitWithOptionsReplaysRequestID(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	card := testCard()
	opts := CreateOptions{RequestID: "req-1", Caller: "scheduler-a"}

	created, replayed, err := store.AdmitWithOptions(pod, placement, card, 1000, opts)
	if err != nil || replayed {
		t.Fatalf("first admit = %+v, replayed=%v, err=%v", created, replayed, err)
	}
	if created.RequestID != "req-1" || created.Caller != "scheduler-a" || created.State != model.LeaseActive {
		t.Fatalf("created lease = %+v", created)
	}
	if store.Revision() != 1 {
		t.Fatalf("revision after first admit = %d, want 1", store.Revision())
	}

	again, replayed, err := store.AdmitWithOptions(pod, placement, card, 1100, opts)
	if err != nil {
		t.Fatalf("replay admit: %v", err)
	}
	if !replayed || again.ID != created.ID || again.State != model.LeaseActive {
		t.Fatalf("replay = %+v, replayed=%v, want lease %s", again, replayed, created.ID)
	}
	if store.Revision() != 1 {
		t.Fatalf("replay changed revision to %d, want 1", store.Revision())
	}

	// A different payload under the same request id is a conflict.
	otherPod := model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	if _, _, err := store.AdmitWithOptions(otherPod, placement, card, 1200, opts); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused request_id with another pod: err = %v, want ErrConflict", err)
	}
	// A different caller cannot replay someone else's request id.
	otherCaller := opts
	otherCaller.Caller = "scheduler-b"
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 1200, otherCaller); !errors.Is(err, ErrForbidden) {
		t.Fatalf("request_id replay by another caller: err = %v, want ErrForbidden", err)
	}
	// A foreign caller must not learn payload mismatches through a different
	// error even when it changes the pod fields.
	if _, _, err := store.AdmitWithOptions(otherPod, placement, card, 1200, otherCaller); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign caller with different payload: err = %v, want ErrForbidden", err)
	}
	// A duplicate live pod with a new request id still conflicts.
	secondRequest := opts
	secondRequest.RequestID = "req-2"
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 1200, secondRequest); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate live pod: err = %v, want ErrConflict", err)
	}

	// Replaying after completion returns the terminal lease instead of opening
	// a second lease for the same request key.
	if _, err := store.CompleteAs(created.ID, "scheduler-a", 1300); err != nil {
		t.Fatal(err)
	}
	terminal, replayed, err := store.AdmitWithOptions(pod, placement, card, 1400, opts)
	if err != nil {
		t.Fatalf("terminal replay: %v", err)
	}
	if !replayed || terminal.ID != created.ID || terminal.State != model.LeaseReleased {
		t.Fatalf("terminal replay = %+v, replayed=%v", terminal, replayed)
	}
}

func TestStoreCallerOwnershipOnTransitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	card := testCard()
	created, _, err := store.ReserveWithOptions(pod, placement, card, 1000, CreateOptions{Caller: "scheduler-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivateAs(created.ID, "scheduler-b", 1100); !errors.Is(err, ErrForbidden) {
		t.Fatalf("activate by another caller: err = %v, want ErrForbidden", err)
	}
	if _, err := store.MarkActiveAs(created.ID, "scheduler-b", 1100); !errors.Is(err, ErrForbidden) {
		t.Fatalf("heartbeat by another caller: err = %v, want ErrForbidden", err)
	}
	if _, err := store.UnreserveAs(created.ID, "scheduler-b", 1100); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unreserve by another caller: err = %v, want ErrForbidden", err)
	}
	if _, err := store.ActivateAs(created.ID, "scheduler-a", 1100); err != nil {
		t.Fatalf("activate by owner: %v", err)
	}
	if _, err := store.CompleteAs(created.ID, "scheduler-b", 1200); !errors.Is(err, ErrForbidden) {
		t.Fatalf("complete by another caller: err = %v, want ErrForbidden", err)
	}
	if _, err := store.CompleteAs(created.ID, "scheduler-a", 1200); err != nil {
		t.Fatalf("complete by owner: %v", err)
	}

	// A lease written without caller metadata is a legacy unowned lease.
	// Named callers cannot mutate it; the shared-token admin compatibility
	// path can still release it during migration.
	legacy, err := store.Admit(model.Pod{ID: "pod-legacy", Slices: 1, MemoryMiB: 1024}, placement, card, 1300)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteAs(legacy.ID, "scheduler-b", 1400); !errors.Is(err, ErrForbidden) {
		t.Fatalf("named caller complete legacy lease: err = %v, want ErrForbidden", err)
	}
	if _, _, err := store.CompleteWithOptions(legacy.ID, 1400, TransitionOptions{Caller: "default", Admin: true}); err != nil {
		t.Fatalf("admin complete legacy lease: %v", err)
	}
}

func TestStoreConcurrentIdempotentAdmit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	first, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	card := testCard()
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
			lease, replayed, err := s.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "same-request"})
			results <- result{lease: lease, replayed: replayed, err: err}
		}(store)
	}
	wg.Wait()
	close(results)
	var ids []string
	replays := 0
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent idempotent admit: %v", res.err)
		}
		ids = append(ids, res.lease.ID)
		if res.replayed {
			replays++
		}
	}
	if len(ids) != 2 || ids[0] != ids[1] {
		t.Fatalf("concurrent idempotent admit returned ids %v, want the same lease", ids)
	}
	if replays != 1 {
		t.Fatalf("replayed count = %d, want 1", replays)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if leases := reopened.Manager().List(); len(leases) != 1 {
		t.Fatalf("journal has %d leases, want 1: %+v", len(leases), leases)
	}
}

func TestRestoreRejectsDuplicateRequestID(t *testing.T) {
	manager := New()
	err := manager.Restore([]model.Lease{
		{ID: "lease-1", PodID: "pod-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"}, State: model.LeaseActive, StartMillis: 1000, LastActiveMillis: 1000, RequestID: "dup"},
		{ID: "lease-2", PodID: "pod-2", Placement: model.Placement{Node: "node-a", CardID: "card-a"}, State: model.LeaseActive, StartMillis: 1000, LastActiveMillis: 1000, RequestID: "dup"},
	})
	if err == nil {
		t.Fatal("Restore accepted duplicate request_id values")
	}
}
