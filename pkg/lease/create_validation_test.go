package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestStoreRejectsPodsThatWouldCorruptRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	cases := []model.Pod{
		{ID: "", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-negative-priority", Slices: 1, MemoryMiB: 1024, Priority: -1},
		{ID: "pod-negative-deadline", Slices: 1, MemoryMiB: 1024, DeadlineMillis: -1},
	}
	for _, pod := range cases {
		if _, err := store.Admit(pod, placement, card, 1000); !errors.Is(err, ErrCapacity) {
			t.Fatalf("Admit(%+v) error = %v, want ErrCapacity", pod, err)
		}
		if _, err := store.Reserve(pod, placement, card, 1000); !errors.Is(err, ErrCapacity) {
			t.Fatalf("Reserve(%+v) error = %v, want ErrCapacity", pod, err)
		}
	}
	if len(store.Manager().List()) != 0 || store.Revision() != 0 {
		t.Fatalf("rejected creates mutated state: leases=%+v revision=%d", store.Manager().List(), store.Revision())
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("journal after rejected creates does not reopen: %v", err)
	}
	if len(reopened.Manager().List()) != 0 {
		t.Fatalf("reopened leases = %+v, want none", reopened.Manager().List())
	}
	if _, err := store.Admit(model.Pod{ID: "pod-valid", Slices: 1, MemoryMiB: 1024}, placement, card, 1000); err != nil {
		t.Fatalf("valid admit failed: %v", err)
	}
}

func TestManagerRejectsPodsThatWouldCorruptRestore(t *testing.T) {
	m := New()
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	invalid := []model.Pod{
		{ID: "", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-negative-priority", Slices: 1, MemoryMiB: 1024, Priority: -1},
		{ID: "pod-negative-deadline", Slices: 1, MemoryMiB: 1024, DeadlineMillis: -1},
		{ID: "pod-negative-slices", Slices: -1, MemoryMiB: 1024},
		{ID: "pod-negative-memory", Slices: 1, MemoryMiB: -1},
	}
	for _, pod := range invalid {
		if got := m.Acquire(pod, placement, 0); got.ID != "" {
			t.Fatalf("Acquire(%+v) = %+v, want zero lease", pod, got)
		}
		if got := m.Reserve(pod, placement, 0); got.ID != "" {
			t.Fatalf("Reserve(%+v) = %+v, want zero lease", pod, got)
		}
	}
	if got := m.Acquire(model.Pod{ID: "pod-valid", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-a"}, 0); got.ID != "" {
		t.Fatalf("Acquire without placement card returned %+v", got)
	}
	if leases := m.List(); len(leases) != 0 {
		t.Fatalf("invalid creates left leases: %+v", leases)
	}
}
