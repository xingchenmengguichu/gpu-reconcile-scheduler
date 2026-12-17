package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func injectPostRenameSyncFailure(t *testing.T) {
	t.Helper()
	previous := journalSyncDir
	journalSyncDir = func(string) error { return errors.New("injected directory sync failure") }
	t.Cleanup(func() { journalSyncDir = previous })
}

func TestAdmitCommitUncertainKeepsCommittedLease(t *testing.T) {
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
	injectPostRenameSyncFailure(t)

	created, _, err := store.AdmitWithOptions(
		model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2000,
		CreateOptions{RequestID: "req-2"},
	)
	if !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("admit error = %v, want ErrCommitUncertain", err)
	}
	if created.ID == "" || created.State != model.LeaseActive {
		t.Fatalf("returned lease = %+v, want committed active lease", created)
	}
	if store.Revision() != 2 {
		t.Fatalf("revision = %d, want 2", store.Revision())
	}
	if got, ok := store.Manager().Get(created.ID); !ok || got.State != model.LeaseActive {
		t.Fatalf("committed lease was rolled back from memory: %+v ok=%v", got, ok)
	}
	leases, err := (&Journal{Path: path}).Load()
	if err != nil {
		t.Fatalf("load committed journal: %v", err)
	}
	if len(leases) != 2 {
		t.Fatalf("journal leases = %d, want 2", len(leases))
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Revision() != 2 || len(reopened.Manager().List()) != 2 {
		t.Fatalf("reopened revision=%d leases=%d, want 2/2", reopened.Revision(), len(reopened.Manager().List()))
	}
	// A replay of the same request after the uncertainty must return the
	// committed lease instead of creating a second one.
	replayedLease, replayed, err := store.AdmitWithOptions(
		model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2100,
		CreateOptions{RequestID: "req-2"},
	)
	if err != nil || !replayed || replayedLease.ID != created.ID {
		t.Fatalf("replay = %+v replayed=%v err=%v", replayedLease, replayed, err)
	}
}

func TestTransitionAndReclaimCommitUncertainKeepState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	injectPostRenameSyncFailure(t)

	completed, _, err := store.CompleteWithOptions(first.ID, 2000, TransitionOptions{RequestID: "complete-1"})
	if !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("complete error = %v, want ErrCommitUncertain", err)
	}
	if completed.State != model.LeaseReleased || completed.EndMillis != 2000 {
		t.Fatalf("completed lease = %+v, want committed released state", completed)
	}
	stored, _ := store.Manager().Get(first.ID)
	if stored.State != model.LeaseReleased {
		t.Fatalf("in-memory lease state = %s, want released", stored.State)
	}
	if store.Revision() != 2 {
		t.Fatalf("revision after complete = %d, want 2", store.Revision())
	}

	second, err := store.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 3000)
	if err != nil {
		// The injected sync failure is still active; admit should also be
		// ErrCommitUncertain and keep the lease.
		if !errors.Is(err, ErrCommitUncertain) {
			t.Fatalf("second admit error = %v", err)
		}
	}
	if second.ID == "" {
		t.Fatal("second admit returned no lease under commit uncertainty")
	}
	reclaimed, err := store.Reclaim(5000, 1000)
	if !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("reclaim error = %v, want ErrCommitUncertain", err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != second.ID {
		t.Fatalf("reclaimed = %+v, want second lease", reclaimed)
	}
	if got, _ := store.Manager().Get(second.ID); got.State != model.LeaseExpired {
		t.Fatalf("in-memory lease state = %s, want expired", got.State)
	}
}

func TestSaveAndCompactCommitUncertainAdvanceState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(created.ID, 2000); err != nil {
		t.Fatal(err)
	}
	before := store.Revision()
	injectPostRenameSyncFailure(t)

	if err := store.Save(); !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("save error = %v, want ErrCommitUncertain", err)
	}
	if store.Revision() != before+1 {
		t.Fatalf("revision after save uncertainty = %d, want %d", store.Revision(), before+1)
	}
	removed, err := store.CompactWithOptions(3000, CompactOptions{NowMillis: 4000})
	if !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("compact error = %v, want ErrCommitUncertain", err)
	}
	if removed != 1 {
		t.Fatalf("compact removed = %d, want 1", removed)
	}
	if len(store.Manager().List()) != 0 {
		t.Fatalf("compacted lease was restored in memory: %+v", store.Manager().List())
	}
	if store.Revision() != before+2 {
		t.Fatalf("revision after compact uncertainty = %d, want %d", store.Revision(), before+2)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Revision() != before+2 || len(reopened.Manager().List()) != 0 {
		t.Fatalf("reopened revision=%d leases=%d, want %d/0", reopened.Revision(), len(reopened.Manager().List()), before+2)
	}
}

func TestTakeoverCommitUncertainAdoptsEpoch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	writer, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000); err != nil {
		t.Fatal(err)
	}
	candidate, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	injectPostRenameSyncFailure(t)

	epoch, err := candidate.Takeover()
	if !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("takeover error = %v, want ErrCommitUncertain", err)
	}
	if epoch != 1 || candidate.Epoch() != 1 || candidate.Revision() != 2 {
		t.Fatalf("takeover epoch=%d store epoch=%d revision=%d, want 1/1/2", epoch, candidate.Epoch(), candidate.Revision())
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Epoch() != 1 || reopened.Revision() != 2 || len(reopened.Manager().List()) != 1 {
		t.Fatalf("reopened epoch=%d revision=%d leases=%d", reopened.Epoch(), reopened.Revision(), len(reopened.Manager().List()))
	}
}
