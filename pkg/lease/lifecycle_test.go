package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestStoreCompleteAbortAndRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	lease1, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	lease2, err := store.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if store.Revision() != 2 {
		t.Fatalf("revision after two admits = %d, want 2", store.Revision())
	}
	completed, err := store.Complete(lease1.ID, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if completed.State != model.LeaseReleased || completed.EndMillis != 2000 {
		t.Fatalf("completed lease = %+v", completed)
	}
	aborted, err := store.Abort(lease2.ID, 3000)
	if err != nil {
		t.Fatal(err)
	}
	if aborted.State != model.LeaseFailed || aborted.EndMillis != 3000 {
		t.Fatalf("aborted lease = %+v", aborted)
	}
	if _, err := store.Complete(lease1.ID, 4000); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("completing terminal lease error = %v, want ErrInvalidTransition", err)
	}
	if _, err := store.Complete("lease-missing", 4000); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("completing unknown lease error = %v, want ErrLeaseNotFound", err)
	}
	if store.Revision() != 4 {
		t.Fatalf("revision after transitions = %d, want 4", store.Revision())
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Revision() != 4 {
		t.Fatalf("reopened revision = %d, want 4", reopened.Revision())
	}
	for _, want := range []model.Lease{
		{ID: lease1.ID, State: model.LeaseReleased, EndMillis: 2000},
		{ID: lease2.ID, State: model.LeaseFailed, EndMillis: 3000},
	} {
		got, ok := reopened.Manager().Get(want.ID)
		if !ok || got.State != want.State || got.EndMillis != want.EndMillis {
			t.Fatalf("reopened lease %s = %+v, want state=%s end=%d", want.ID, got, want.State, want.EndMillis)
		}
	}
}

func TestStoreReclaimPersistsExpiredLeases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	idle, err := store.Admit(model.Pod{ID: "pod-idle", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	live, err := store.Admit(model.Pod{ID: "pod-live", Slices: 1, MemoryMiB: 1024}, placement, card, 9000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reclaim(-1, 5000); err == nil {
		t.Fatal("negative nowMillis should fail")
	}
	if _, err := store.Reclaim(10000, -1); err == nil {
		t.Fatal("negative idle window should fail")
	}
	expired, err := store.Reclaim(10000, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired[0].ID != idle.ID || expired[0].State != model.LeaseExpired {
		t.Fatalf("expired leases = %+v, want only %s expired", expired, idle.ID)
	}
	again, err := store.Reclaim(10000, 5000)
	if err != nil || len(again) != 0 {
		t.Fatalf("second reclaim = %+v, %v; want none, nil", again, err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	gotIdle, ok := reopened.Manager().Get(idle.ID)
	if !ok || gotIdle.State != model.LeaseExpired || gotIdle.EndMillis != 10000 {
		t.Fatalf("reopened idle lease = %+v, want expired at 10000", gotIdle)
	}
	gotLive, ok := reopened.Manager().Get(live.ID)
	if !ok || gotLive.State != model.LeaseActive {
		t.Fatalf("reopened live lease = %+v, want active", gotLive)
	}
}
