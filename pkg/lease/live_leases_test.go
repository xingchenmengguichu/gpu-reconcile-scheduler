package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestStoreLiveLeasesReturnsSortedLiveViewAndFencesLikeSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	active, err := store.Admit(model.Pod{ID: "pod-active", PodUID: "uid-active", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.Reserve(model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := store.Admit(model.Pod{ID: "pod-terminal", PodUID: "uid-terminal", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(terminal.ID, 1500); err != nil {
		t.Fatal(err)
	}
	live, err := store.LiveLeases()
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 2 || live[0].ID != active.ID || live[1].ID != pending.ID {
		t.Fatalf("live leases = %+v, want active then pending", live)
	}
	for _, current := range live {
		if current.State != model.LeaseActive && current.State != model.LeasePending {
			t.Fatalf("live lease has terminal state: %+v", current)
		}
	}

	// A second store reloads an external mutation through LiveLeases with the
	// same consistency as Snapshot.
	reader, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	extra, err := store.Reserve(model.Pod{ID: "pod-extra", Slices: 1, MemoryMiB: 1024}, placement, card, 1600)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := reader.LiveLeases()
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded) != 3 || reloaded[2].ID != extra.ID {
		t.Fatalf("reloaded live leases = %+v, want external reservation %s", reloaded, extra.ID)
	}

	next, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Takeover(); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.LiveLeases(); !errors.Is(err, ErrFenced) {
		t.Fatalf("LiveLeases after takeover error = %v, want ErrFenced", err)
	}
	if _, err := store.LiveLeases(); !errors.Is(err, ErrFenced) {
		t.Fatalf("original LiveLeases after takeover error = %v, want ErrFenced", err)
	}
}

func TestManagerLiveLeasesExcludesTerminalLeases(t *testing.T) {
	manager := New()
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pending := manager.Reserve(model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, placement, 1000)
	active := manager.Acquire(model.Pod{ID: "pod-active", PodUID: "uid-active", Slices: 1, MemoryMiB: 1024}, placement, 1000)
	released := manager.Acquire(model.Pod{ID: "pod-released", PodUID: "uid-released", Slices: 1, MemoryMiB: 1024}, placement, 1000)
	if _, ok := manager.Release(released.ID, model.LeaseReleased, 1500); !ok {
		t.Fatal("release failed")
	}
	live := manager.LiveLeases()
	if len(live) != 2 || live[0].ID != pending.ID || live[1].ID != active.ID {
		t.Fatalf("manager live leases = %+v, want pending then active by id", live)
	}
}
