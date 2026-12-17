package lease

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestAcquireReleaseReclaim(t *testing.T) {
	m := New()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024, Tenant: "tenant-a"}
	l := m.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	if l.State != model.LeaseActive {
		t.Fatalf("state = %s, want active", l.State)
	}

	if !m.MarkActive(l.ID, 500) {
		t.Fatal("active lease should accept MarkActive")
	}
	if got := m.Reclaim(1000, 1000); len(got) != 0 {
		t.Fatalf("lease should not be reclaimed yet: %+v", got)
	}
	if got := m.Reclaim(2000, 1000); len(got) != 1 || got[0].State != model.LeaseExpired {
		t.Fatalf("lease should be reclaimed: %+v", got)
	}
	if m.MarkActive(l.ID, 2500) {
		t.Fatal("terminal lease must not accept MarkActive")
	}

	if _, ok := m.Release(l.ID, model.LeaseReleased, 3000); ok {
		t.Fatal("a terminal lease must not be released again")
	}
}

func TestReleaseRejectsNonTerminalTarget(t *testing.T) {
	m := New()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l := m.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	if _, ok := m.Release(l.ID, model.LeaseActive, 1000); ok {
		t.Fatal("release to active must be rejected")
	}
	if lease, _ := m.Get(l.ID); lease.State != model.LeaseActive {
		t.Fatalf("lease state changed: %+v", lease)
	}
}

func TestClaimIsSingleOwner(t *testing.T) {
	m := New()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l := m.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	allowed := []model.LeaseState{model.LeaseActive}
	if _, ok := m.Claim(l.ID, allowed, model.LeaseReleased, 1000); !ok {
		t.Fatal("first claim should succeed")
	}
	if _, ok := m.Claim(l.ID, allowed, model.LeaseFailed, 1001); ok {
		t.Fatal("second claim must fail")
	}
}

func TestReleaseActive(t *testing.T) {
	m := New()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l := m.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	released, ok := m.Release(l.ID, model.LeaseReleased, 1000)
	if !ok || released.State != model.LeaseReleased || released.EndMillis != 1000 {
		t.Fatalf("unexpected release: %+v ok=%v", released, ok)
	}
}

func TestReleaseUnknown(t *testing.T) {
	m := New()
	if _, ok := m.Release("missing", model.LeaseReleased, 0); ok {
		t.Fatal("unknown lease must not be released")
	}
}

func TestListSorted(t *testing.T) {
	m := New()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	m.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	m.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-1"}, 0)
	list := m.List()
	if len(list) != 2 || list[0].ID != "lease-1" || list[1].ID != "lease-2" {
		t.Fatalf("list is not sorted: %+v", list)
	}
}

func TestSnapshotRestore(t *testing.T) {
	m := New()
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024, Tenant: "a"}
	active := m.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	pending := m.Reserve(pod, model.Placement{Node: "node-0", CardID: "card-1"}, 0)

	restored := New()
	if err := restored.Restore(m.Snapshot()); err != nil {
		t.Fatal(err)
	}
	list := restored.List()
	if len(list) != 2 || list[0].ID != active.ID || list[1].ID != pending.ID {
		t.Fatalf("unexpected restored leases: %+v", list)
	}
	if list[0].State != model.LeaseActive || list[1].State != model.LeasePending {
		t.Fatalf("states were not preserved: %+v", list)
	}
	next := restored.Acquire(pod, model.Placement{Node: "node-0", CardID: "card-2"}, 0)
	if next.ID != "lease-3" {
		t.Fatalf("sequence was not restored: %s", next.ID)
	}
}

func TestRestoreDuplicate(t *testing.T) {
	m := New()
	l := model.Lease{ID: "lease-1"}
	if err := m.Restore([]model.Lease{l, l}); err == nil {
		t.Fatal("duplicate lease IDs must be rejected")
	}
}

func TestRestoreRejectsInvalidLease(t *testing.T) {
	cases := []model.Lease{
		{ID: "lease-1", State: model.LeaseActive},
		{ID: "lease-1", State: "bogus", PodID: "pod-0", Placement: model.Placement{CardID: "card-0"}},
		{ID: "lease-1", State: model.LeaseActive, PodID: "pod-0", Placement: model.Placement{CardID: "card-0"}, MemoryMiB: -1},
		{ID: "lease-1", State: model.LeaseReleased, PodID: "pod-0", Placement: model.Placement{CardID: "card-0"}, StartMillis: 5, EndMillis: 4},
	}
	for _, lease := range cases {
		if err := New().Restore([]model.Lease{lease}); err == nil {
			t.Fatalf("invalid lease was accepted: %+v", lease)
		}
	}
}
