package lease

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestManagerRejectsNegativeAndRegressingClocks(t *testing.T) {
	m := New()
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	if got := m.Acquire(pod, placement, -1); got.ID != "" {
		t.Fatalf("negative acquire returned %+v", got)
	}
	active := m.Acquire(pod, placement, 1000)
	pending := m.Reserve(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, 1000)

	if _, ok := m.Activate(pending.ID, 999); ok {
		t.Fatal("pending activate regressed below start")
	}
	if _, ok := m.ActivateAll([]string{pending.ID}, 999); ok {
		t.Fatal("ActivateAll regressed below start")
	}
	if m.MarkActive(active.ID, 999) {
		t.Fatal("MarkActive regressed below start")
	}
	if _, ok := m.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, 999); ok {
		t.Fatal("Claim regressed below start")
	}
	if _, ok := m.Release(active.ID, model.LeaseReleased, 999); ok {
		t.Fatal("Release regressed below start")
	}
	if _, ok := m.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, -1); ok {
		t.Fatal("Claim accepted a negative timestamp")
	}
	if got, ok := m.Get(pending.ID); !ok || got.State != model.LeasePending {
		t.Fatalf("failed activate changed pending lease: %+v", got)
	}

	if !m.MarkActive(active.ID, 1500) {
		t.Fatal("valid MarkActive failed")
	}
	if _, ok := m.Activate(pending.ID, 1600); !ok {
		t.Fatal("valid activate failed")
	}
	if _, ok := m.Claim(active.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 1600); !ok {
		t.Fatal("valid complete failed")
	}
	if err := m.Restore(m.Snapshot()); err != nil {
		t.Fatalf("mutated leases do not round-trip restore: %v", err)
	}
}
