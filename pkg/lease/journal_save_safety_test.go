package lease

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestJournalSaveRejectsStaleRevisionAgainstStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000); err != nil {
		t.Fatal(err)
	}
	journal := &Journal{Path: path}
	if _, err := journal.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2000); err != nil {
		t.Fatal(err)
	}
	if err := journal.Save([]model.Lease{}); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale Journal.Save error = %v, want ErrStaleRevision", err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if leases := reopened.Manager().List(); len(leases) != 2 {
		t.Fatalf("stale Journal.Save overwrote the journal: %+v", leases)
	}
	if reopened.Revision() != 2 {
		t.Fatalf("revision after stale Journal.Save = %d, want 2", reopened.Revision())
	}

	// Reloading observes the newer revision, and the next Save advances it.
	if _, err := journal.Load(); err != nil {
		t.Fatal(err)
	}
	if err := journal.Save(nil); err != nil {
		t.Fatalf("Journal.Save after Load: %v", err)
	}
	file, exists, err := (&Journal{Path: path}).loadFile()
	if err != nil || !exists {
		t.Fatalf("load after Journal.Save: exists=%v err=%v", exists, err)
	}
	if file.Revision != 3 {
		t.Fatalf("revision after Journal.Save = %d, want 3", file.Revision)
	}
	// The Store still holds revision 2 and must not overwrite the external save.
	if err := store.Save(); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("Store.Save after external Journal.Save = %v, want ErrStaleRevision", err)
	}
}

func TestJournalSaveWaitsForWriterLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	release, err := TryLockWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- (&Journal{Path: path}).Save(nil) }()
	select {
	case err := <-done:
		t.Fatalf("Journal.Save bypassed the advisory writer lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Journal.Save after lock release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Journal.Save did not complete after the writer lock was released")
	}
}

func TestJournalSaveSerializesWithConcurrentStoreWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 1000, MemoryMiB: 1 << 30}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	const iterations = 40

	var storeOK, journalOK atomic.Int64
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			if _, err := store.Admit(
				model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 1024},
				placement, card, int64(1000+i),
			); err != nil {
				t.Errorf("store admit %d: %v", i, err)
				return
			}
			storeOK.Add(1)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			if err := (&Journal{Path: path}).Save(nil); err != nil {
				t.Errorf("journal save %d: %v", i, err)
				return
			}
			journalOK.Add(1)
		}
	}()
	close(start)
	wg.Wait()

	successes := storeOK.Load() + journalOK.Load()
	if successes != 2*iterations {
		t.Fatalf("successful concurrent writes = %d, want %d", successes, 2*iterations)
	}
	file, exists, err := (&Journal{Path: path}).loadFile()
	if err != nil || !exists {
		t.Fatalf("load after concurrent writes: exists=%v err=%v", exists, err)
	}
	if file.Revision != uint64(successes) {
		t.Fatalf("final revision = %d, want %d serialized writes", file.Revision, successes)
	}
	if _, err := OpenStore(path); err != nil {
		t.Fatalf("journal after concurrent writes is invalid: %v", err)
	}
}
