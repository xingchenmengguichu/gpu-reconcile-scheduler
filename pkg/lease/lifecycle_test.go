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

func TestStoreReserveActivateUnreserveAndHeartbeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := store.Reserve(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if reserved.State != model.LeasePending {
		t.Fatalf("reserved lease = %+v, want pending", reserved)
	}
	if _, err := store.Unreserve("lease-missing", 1500); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("unreserve unknown error = %v, want ErrLeaseNotFound", err)
	}
	activated, err := store.Activate(reserved.ID, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if activated.State != model.LeaseActive || activated.LastActiveMillis != 2000 {
		t.Fatalf("activated lease = %+v", activated)
	}
	if _, err := store.Unreserve(reserved.ID, 2500); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("unreserve active error = %v, want ErrInvalidTransition", err)
	}
	active, err := store.MarkActive(reserved.ID, 3000)
	if err != nil {
		t.Fatal(err)
	}
	if active.LastActiveMillis != 3000 {
		t.Fatalf("marked lease = %+v, want LastActiveMillis 3000", active)
	}
	if _, err := store.MarkActive(reserved.ID, 2500); !errors.Is(err, ErrClockRegression) {
		t.Fatalf("backwards heartbeat error = %v, want ErrClockRegression", err)
	}
	pending, err := store.Reserve(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 4000)
	if err != nil {
		t.Fatal(err)
	}
	unreserved, err := store.Unreserve(pending.ID, 4500)
	if err != nil {
		t.Fatal(err)
	}
	if unreserved.State != model.LeaseFailed {
		t.Fatalf("unreserved lease = %+v, want failed", unreserved)
	}
	if _, err := store.Activate(pending.ID, 5000); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("activate terminal error = %v, want ErrInvalidTransition", err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Manager().Get(reserved.ID)
	if !ok || got.State != model.LeaseActive || got.LastActiveMillis != 3000 {
		t.Fatalf("reopened active lease = %+v", got)
	}
	gotPending, ok := reopened.Manager().Get(pending.ID)
	if !ok || gotPending.State != model.LeaseFailed || gotPending.EndMillis != 4500 {
		t.Fatalf("reopened unreserved lease = %+v", gotPending)
	}
}

func TestStoreCheckWritableAndSnapshotFencing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CheckWritable(); err != nil {
		t.Fatalf("CheckWritable on new path: %v", err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Epoch != 0 || snap.Revision != 0 || len(snap.Leases) != 0 {
		t.Fatalf("initial snapshot = %+v", snap)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	if _, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000); err != nil {
		t.Fatal(err)
	}
	snap, err = store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != 1 || len(snap.Leases) != 1 || snap.Leases[0].State != model.LeaseActive {
		t.Fatalf("snapshot after admit = %+v", snap)
	}
	next, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Takeover(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Snapshot(); !errors.Is(err, ErrFenced) {
		t.Fatalf("stale snapshot error = %v, want ErrFenced", err)
	}
	if err := store.CheckWritable(); !errors.Is(err, ErrFenced) {
		t.Fatalf("stale writable check error = %v, want ErrFenced", err)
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
