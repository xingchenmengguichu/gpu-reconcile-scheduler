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

	m.MarkActive(l.ID, 500)
	if got := m.Reclaim(1000, 1000); len(got) != 0 {
		t.Fatalf("lease should not be reclaimed yet: %+v", got)
	}
	if got := m.Reclaim(2000, 1000); len(got) != 1 || got[0].State != model.LeaseExpired {
		t.Fatalf("lease should be reclaimed: %+v", got)
	}

	if _, ok := m.Release(l.ID, model.LeaseReleased, 3000); ok {
		t.Fatal("a terminal lease must not be released again")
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
