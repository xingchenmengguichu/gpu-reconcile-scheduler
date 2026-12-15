package lease

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestJournalRoundTripAndSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	first, err := store.Admit(
		model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Admit(
		model.Pod{ID: "pod-2", Slices: 2, MemoryMiB: 2048},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 2000,
	)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != "lease-1" || second.ID != "lease-2" {
		t.Fatalf("lease IDs = %q, %q; want lease-1, lease-2", first.ID, second.ID)
	}
	if _, ok := store.Manager().Release(second.ID, model.LeaseReleased, 3000); !ok {
		t.Fatal("release failed")
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}

	restarted, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	leases := restarted.Manager().List()
	if len(leases) != 2 || leases[0].ID != "lease-1" || leases[0].State != model.LeaseActive {
		t.Fatalf("restored leases = %+v", leases)
	}
	if leases[1].ID != "lease-2" || leases[1].State != model.LeaseReleased || leases[1].EndMillis != 3000 {
		t.Fatalf("restored terminal lease = %+v", leases[1])
	}
	third, err := restarted.Admit(
		model.Pod{ID: "pod-3", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 4000,
	)
	if err != nil {
		t.Fatal(err)
	}
	if third.ID != "lease-3" {
		t.Fatalf("lease after restart = %q, want lease-3", third.ID)
	}
}

func TestStoreRejectsDoubleAdmitAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}

	first, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000); err != nil {
		t.Fatal(err)
	}

	// A second process takes over the journal after the first one stops. It
	// reloads the saved occupancy and cannot admit the same capacity again.
	second, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if leases := second.Manager().List(); len(leases) != 1 || leases[0].PodID != "pod-1" {
		t.Fatalf("second writer restored %+v", leases)
	}
	if _, err := second.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1536}, placement, card, 2000); !errors.Is(err, ErrConflict) {
		t.Fatalf("overcommitting admit error = %v, want ErrConflict", err)
	}
	if _, err := second.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 2000); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate pod admit error = %v, want ErrConflict", err)
	}
	if _, err := second.Admit(model.Pod{ID: "pod-3", Slices: 1, MemoryMiB: 1024}, placement, card, 2000); err != nil {
		t.Fatalf("exact-fit admit: %v", err)
	}
	leases := second.Manager().List()
	if len(leases) != 2 {
		t.Fatalf("leases = %+v, want two live leases", leases)
	}
}

func TestStoreRejectsPodLargerThanCard(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 1024}
	_, err = store.Admit(
		model.Pod{ID: "pod-1", Slices: 2, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000,
	)
	if !errors.Is(err, ErrCapacity) {
		t.Fatalf("admit error = %v, want ErrCapacity", err)
	}
}

func TestOpenStoreRejectsCorruptJournal(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"invalid json":    "{",
		"unknown version": `{"version":99,"leases":[]}`,
		"invalid lease":   `{"version":1,"leases":[{"ID":""}]}`,
		"missing pod":     `{"version":1,"leases":[{"ID":"lease-1","Placement":{"CardID":"card-a"},"State":"active"}]}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name+".json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenStore(path); err == nil {
				t.Fatal("OpenStore accepted an invalid journal")
			}
		})
	}
}

func TestJournalMissingFileIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if leases := store.Manager().List(); len(leases) != 0 {
		t.Fatalf("leases = %+v, want none", leases)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("journal not created: %v", err)
	}
}
