package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestLeaseMetadataRoundTripAndReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	pod := model.Pod{
		ID: "ns/pod", PodUID: "uid-1", Slices: 1, MemoryMiB: 1024, DurationMillis: 5000,
	}
	opts := CreateOptions{RequestID: "create-1", DeviceID: "node-a/gpu-0", PartitionID: "part-0"}
	lease, replayed, err := store.ReserveWithOptions(
		pod, model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000, opts,
	)
	if err != nil {
		t.Fatalf("ReserveWithOptions: %v", err)
	}
	if replayed || lease.PodUID != "uid-1" || lease.DurationMillis != 5000 ||
		lease.DeviceID != "node-a/gpu-0" || lease.PartitionID != "part-0" {
		t.Fatalf("created lease = %+v, replayed=%v", lease, replayed)
	}
	replay, replayed, err := store.ReserveWithOptions(
		pod, model.Placement{Node: "node-a", CardID: "card-a"}, card, 2000, opts,
	)
	if err != nil || !replayed || replay.ID != lease.ID || replay.StartMillis != 1000 {
		t.Fatalf("replay = %+v replayed=%v err=%v", replay, replayed, err)
	}
	otherOpts := opts
	otherOpts.DeviceID = "node-a/gpu-1"
	if _, _, err := store.ReserveWithOptions(
		pod, model.Placement{Node: "node-a", CardID: "card-a"}, card, 3000, otherOpts,
	); !errors.Is(err, ErrConflict) {
		t.Fatalf("different device replay error = %v, want ErrConflict", err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Manager().Get(lease.ID)
	if !ok || got.PodUID != "uid-1" || got.DurationMillis != 5000 ||
		got.DeviceID != "node-a/gpu-0" || got.PartitionID != "part-0" {
		t.Fatalf("reopened lease = %+v, ok=%v", got, ok)
	}
}

func TestLeasePodUIDSeparatesRecreatedPod(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	first, err := store.Admit(
		model.Pod{ID: "ns/pod", PodUID: "uid-old", Slices: 1, MemoryMiB: 1024}, placement, card, 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(
		model.Pod{ID: "ns/pod", PodUID: "uid-old", Slices: 1, MemoryMiB: 1024}, placement, card, 1100,
	); !errors.Is(err, ErrConflict) {
		t.Fatalf("same UID duplicate error = %v, want ErrConflict", err)
	}
	// A different non-empty UID is a recreated pod, not a duplicate of the old
	// lease; the lifecycle controller is responsible for terminalizing the old
	// UID after its grace window.
	second, err := store.Admit(
		model.Pod{ID: "ns/pod", PodUID: "uid-new", Slices: 1, MemoryMiB: 1024}, placement, card, 1200,
	)
	if err != nil {
		t.Fatalf("recreated pod with different UID: %v", err)
	}
	if second.PodUID != "uid-new" {
		t.Fatalf("new lease = %+v", second)
	}
	if _, err := store.Complete(first.ID, 1300); err != nil {
		t.Fatal(err)
	}
}

func TestLeaseRestoreRejectsInvalidMetadata(t *testing.T) {
	base := model.Lease{
		ID: "lease-1", PodID: "ns/pod", PodUID: "uid-1",
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     model.LeaseActive, StartMillis: 100, LastActiveMillis: 100,
		ActivationMillis: 100, Slices: 1, MemoryMiB: 1024,
	}
	for _, mutate := range []func(*model.Lease){
		func(l *model.Lease) { l.DurationMillis = -1 },
		func(l *model.Lease) { l.PodUID = "bad uid" },
		func(l *model.Lease) { l.DeviceID = "bad\nid" },
		func(l *model.Lease) { l.PartitionID = "bad\tid" },
	} {
		l := base
		mutate(&l)
		if err := New().Restore([]model.Lease{l}); err == nil {
			t.Fatalf("Restore accepted invalid metadata: %+v", l)
		}
	}
}
