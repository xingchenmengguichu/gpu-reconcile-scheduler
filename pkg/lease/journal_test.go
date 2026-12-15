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

func TestJournalSaveRejectsCorruptExistingFile(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"invalid json":    "{",
		"unknown version": `{"version":99,"leases":[]}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name+".json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			err := (&Journal{Path: path}).Save([]model.Lease{})
			if err == nil {
				t.Fatal("Journal.Save overwrote a corrupt or unknown-version journal")
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != content {
				t.Fatalf("journal content changed after failed Save: got %q, want %q", got, content)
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

func TestStoreTakeoverFencesOldWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	old, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if old.Epoch() != 0 {
		t.Fatalf("initial epoch = %d, want 0", old.Epoch())
	}
	if _, err := old.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000); err != nil {
		t.Fatal(err)
	}

	next, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := next.Takeover()
	if err != nil {
		t.Fatal(err)
	}
	if epoch != 1 || next.Epoch() != 1 {
		t.Fatalf("takeover epoch = %d, store epoch = %d; want 1", epoch, next.Epoch())
	}
	if old.Epoch() != 0 {
		t.Fatalf("old store epoch changed to %d", old.Epoch())
	}
	if _, err := old.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2000); !errors.Is(err, ErrFenced) {
		t.Fatalf("stale Admit error = %v, want ErrFenced", err)
	}
	if err := old.Save(); !errors.Is(err, ErrFenced) {
		t.Fatalf("stale Save error = %v, want ErrFenced", err)
	}
	if err := old.Reload(); !errors.Is(err, ErrFenced) {
		t.Fatalf("stale Reload error = %v, want ErrFenced", err)
	}
	if _, err := next.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 3000); err != nil {
		t.Fatalf("new leader admit: %v", err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Epoch() != 1 || len(reopened.Manager().List()) != 2 {
		t.Fatalf("reopened epoch = %d, leases = %+v", reopened.Epoch(), reopened.Manager().List())
	}
	if _, err := reopened.Takeover(); err != nil {
		t.Fatalf("second takeover: %v", err)
	}
	if reopened.Epoch() != 2 {
		t.Fatalf("second takeover epoch = %d, want 2", reopened.Epoch())
	}
}

func TestStoreTakeoverStartsEpochOnMissingJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := store.Takeover()
	if err != nil {
		t.Fatal(err)
	}
	if epoch != 1 || store.Epoch() != 1 {
		t.Fatalf("takeover epoch = %d, store epoch = %d; want 1", epoch, store.Epoch())
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); !errors.Is(err, ErrFenced) {
		t.Fatalf("Save after journal disappearance = %v, want ErrFenced", err)
	}
}

func TestStoreCompactRemovesOldTerminalLeasesAndPreservesSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	admit := func(pod string, at int64) model.Lease {
		t.Helper()
		lease, err := store.Admit(model.Pod{ID: pod, Slices: 1, MemoryMiB: 1024}, placement, card, at)
		if err != nil {
			t.Fatalf("admit %s: %v", pod, err)
		}
		return lease
	}
	lease1 := admit("pod-1", 1000)
	if _, ok := store.Manager().Release(lease1.ID, model.LeaseReleased, 2000); !ok {
		t.Fatal("release lease-1")
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	lease2 := admit("pod-2", 3000)
	if _, ok := store.Manager().Release(lease2.ID, model.LeaseReleased, 4000); !ok {
		t.Fatal("release lease-2")
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	lease3 := admit("pod-3", 5000)
	if lease3.ID != "lease-3" {
		t.Fatalf("lease-3 ID = %q", lease3.ID)
	}
	if _, err := store.Takeover(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Compact(-1); err == nil {
		t.Fatal("negative cutoff should be rejected")
	}
	removed, err := store.Compact(3000)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 2 || leases[0].ID != "lease-2" || leases[1].ID != "lease-3" {
		t.Fatalf("leases after compact = %+v", leases)
	}
	if reopened.Epoch() != 1 {
		t.Fatalf("epoch after compact = %d, want 1", reopened.Epoch())
	}
	next, err := reopened.Admit(model.Pod{ID: "pod-4", Slices: 1, MemoryMiB: 1024}, placement, card, 6000)
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != "lease-4" {
		t.Fatalf("next lease after compact = %q, want lease-4", next.ID)
	}
	// A cutoff at or before an end timestamp keeps that terminal lease.
	if removed, err := reopened.Compact(4000); err != nil || removed != 0 {
		t.Fatalf("boundary compact = %d, %v; want 0, nil", removed, err)
	}
}
