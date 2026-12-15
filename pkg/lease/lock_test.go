package lease

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestStoreConcurrentAdmitSerializesAcrossStores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}

	first, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		lease model.Lease
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for i, store := range []*Store{first, second} {
		wg.Add(1)
		go func(i int, store *Store) {
			defer wg.Done()
			<-start
			lease, err := store.Admit(
				model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 1024},
				placement, card, int64(1000+i),
			)
			results <- result{lease: lease, err: err}
		}(i, store)
	}
	close(start)
	wg.Wait()
	close(results)

	succeeded := 0
	for res := range results {
		if res.err == nil {
			succeeded++
			if res.lease.ID == "" {
				t.Fatal("successful admit returned an empty lease ID")
			}
			continue
		}
		if !errors.Is(res.err, ErrConflict) {
			t.Fatalf("losing admit error = %v, want ErrConflict", res.err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful concurrent admits = %d, want 1", succeeded)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after concurrent admit = %+v, want one active lease", leases)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("writer lock file was not created: %v", err)
	}
}

func TestStoreSaveRejectsStaleRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}

	first, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	lease1, err := first.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2000); err != nil {
		t.Fatal(err)
	}
	if _, ok := second.Manager().Claim(lease1.ID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, 3000); !ok {
		t.Fatal("second store could not mutate its stale in-memory lease")
	}
	if err := second.Save(); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale Save error = %v, want ErrStaleRevision", err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, lease := range reopened.Manager().List() {
		if lease.ID == lease1.ID && lease.State != model.LeaseActive {
			t.Fatalf("stale writer overwrote lease %s state to %s", lease.ID, lease.State)
		}
	}
	if leases := reopened.Manager().List(); len(leases) != 2 {
		t.Fatalf("reopened leases = %+v, want both admissions", leases)
	}
}

func TestOpenStoreAcceptsLegacyJournalWithoutRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"leases":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 1024}
	if _, err := store.Admit(
		model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000,
	); err != nil {
		t.Fatal(err)
	}
	file, exists, err := (&Journal{Path: path}).loadFile()
	if err != nil {
		t.Fatal(err)
	}
	if !exists || file.Revision == 0 {
		t.Fatalf("legacy journal was not upgraded with a revision: exists=%v revision=%d", exists, file.Revision)
	}
}
