package lease

import (
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestReclaimProtectsPendingExactDeviceLeasesStructurally(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	cases := []CreateOptions{
		{RequestID: "reserve-empty-source", DeviceID: "node-a/gpu-0", AllocationID: "alloc-1"},
		{RequestID: "reserve-unknown-source", DeviceID: "node-a/gpu-1", AllocationID: "alloc-2", Source: "custom-lifecycle"},
	}
	for i, opts := range cases {
		pod := model.Pod{ID: "pod-exact-" + opts.RequestID, Slices: 1, MemoryMiB: 1024}
		if _, _, err := store.ReserveWithOptions(pod, placement, card, 1000+int64(i), opts); err != nil {
			t.Fatalf("%s: %v", opts.RequestID, err)
		}
	}
	normalCard := model.Card{ID: "card-b", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	normalPlacement := model.Placement{Node: "node-a", CardID: "card-b"}
	normal, _, err := store.ReserveWithOptions(
		model.Pod{ID: "pod-normal", Slices: 1, MemoryMiB: 1024}, normalPlacement, normalCard, 1000,
		CreateOptions{RequestID: "reserve-normal"},
	)
	if err != nil {
		t.Fatal(err)
	}
	reclaimed, err := store.Reclaim(100_000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != normal.ID {
		t.Fatalf("reclaimed = %+v, want only card-level pending lease %q", reclaimed, normal.ID)
	}
}
