package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestExactDeviceLeaseIdentityBindWindowAndReclaim(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024, DurationMillis: 3000}
	created, _, err := store.ReserveWithOptions(pod, placement, card, 1000, CreateOptions{
		RequestID: "req-1", DeviceID: "node-a/gpu-0", PartitionID: "part-0",
		ClaimID: "default/claim-1", AllocationID: "alloc-1", Source: "placement",
		ScheduledStartMillis: 2000, ScheduledEndMillis: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.AllocationID != "alloc-1" || created.ClaimID != "default/claim-1" || created.ClaimUID != "" {
		t.Fatalf("created = %+v", created)
	}
	if _, _, err := store.ActivateWithOptions(created.ID, 1500, TransitionOptions{RequestID: "activate-early"}); !errors.Is(err, ErrBeforeWindow) {
		t.Fatalf("early activate err = %v, want ErrBeforeWindow", err)
	}
	if _, _, err := store.BindWithOptions(created.ID, 1600, BindOptions{
		ClaimID: "default/claim-1", ClaimUID: "claim-uid-1", RequestID: "bind-claim",
	}); err != nil {
		t.Fatalf("bind claim: %v", err)
	}
	bound, replayed, err := store.BindWithOptions(created.ID, 1700, BindOptions{PodUID: "pod-uid-1", RequestID: "bind-pod"})
	if err != nil || replayed {
		t.Fatalf("bind pod: lease=%+v replayed=%v err=%v", bound, replayed, err)
	}
	if bound.ClaimUID != "claim-uid-1" || bound.PodUID != "pod-uid-1" {
		t.Fatalf("bound identity = %+v", bound)
	}
	// Repeating a binding is a successful no-op, while changing it fails.
	if again, rep, err := store.BindWithOptions(created.ID, 1701, BindOptions{ClaimUID: "claim-uid-1"}); err != nil || !rep || again.ClaimUID != "claim-uid-1" {
		t.Fatalf("idempotent bind: lease=%+v replayed=%v err=%v", again, rep, err)
	}
	if _, _, err := store.BindWithOptions(created.ID, 1702, BindOptions{PodUID: "pod-uid-other"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("rebind pod err = %v, want ErrConflict", err)
	}
	active, _, err := store.ActivateWithOptions(created.ID, 2000, TransitionOptions{RequestID: "activate-ok"})
	if err != nil || active.State != model.LeaseActive {
		t.Fatalf("activate: lease=%+v err=%v", active, err)
	}
	reclaimed, err := store.Reclaim(100_000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 0 {
		t.Fatalf("active exact-device lease was idle-reclaimed: %+v", reclaimed)
	}
	if _, _, err := store.CompleteWithOptions(created.ID, 100_001, TransitionOptions{RequestID: "complete-1"}); err != nil {
		t.Fatal(err)
	}

	// A terminal lease with the same names must not block a new allocation.
	nextPod := model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}
	next, _, err := store.ReserveWithOptions(nextPod, placement, card, 100_100, CreateOptions{
		RequestID: "req-2", DeviceID: "node-a/gpu-0", PartitionID: "part-0",
		ClaimID: "default/claim-1", AllocationID: "alloc-2", Source: "placement",
	})
	if err != nil {
		t.Fatalf("recreate after terminal lease: %v", err)
	}
	if next.ID == created.ID {
		t.Fatal("recreated lease reused terminal lease ID")
	}
	if _, _, err := store.BindWithOptions(next.ID, 100_101, BindOptions{
		ClaimUID: "claim-uid-2", PodUID: "pod-uid-2",
	}); err != nil {
		t.Fatalf("bind new claim UID: %v", err)
	}
}
