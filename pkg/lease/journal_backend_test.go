package lease

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type fakeSnapshotBackend struct {
	mu      sync.Mutex
	data    []byte
	exists  bool
	rev     int64
	term    uint64
	fenced  bool
	unknown bool
}

func (f *fakeSnapshotBackend) Load() ([]byte, int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fenced {
		return nil, 0, false, ErrFenced
	}
	return append([]byte(nil), f.data...), f.rev, f.exists, nil
}

func (f *fakeSnapshotBackend) CompareAndSwap(expected int64, data []byte) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fenced {
		return 0, ErrFenced
	}
	if f.unknown {
		return 0, ErrOutcomeUnknown
	}
	if expected != f.rev {
		return 0, ErrStaleRevision
	}
	f.data = append([]byte(nil), data...)
	f.exists = true
	f.rev++
	return f.rev, nil
}

func (f *fakeSnapshotBackend) CheckWritable() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fenced {
		return ErrFenced
	}
	return nil
}

func (f *fakeSnapshotBackend) Term() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.term
}

func TestOpenStoreWithBackendUsesLinearizableContract(t *testing.T) {
	backend := &fakeSnapshotBackend{term: 7}
	store, err := OpenStoreWithBackend(backend)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend: %v", err)
	}
	if got := store.Epoch(); got != 7 {
		t.Fatalf("epoch = %d, want 7", got)
	}
	card := model.Card{ID: "gpu-0", Node: "node-a", SliceCount: 1, MemoryMiB: 1024, MeasuredFreeMiB: 1024, DeclaredFreeMiB: 1024}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 512, Tenant: "t"}
	created, _, err := store.AdmitWithOptions(pod, model.Placement{CardID: "gpu-0", Node: "node-a"}, card, 1000, CreateOptions{RequestID: "req-1"})
	if err != nil {
		t.Fatalf("AdmitWithOptions: %v", err)
	}
	if backend.rev != 1 {
		t.Fatalf("backend revision = %d, want 1", backend.rev)
	}
	if got := store.Revision(); got != 1 {
		t.Fatalf("store revision = %d, want 1", got)
	}

	reopened, err := OpenStoreWithBackend(backend)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	snap, err := reopened.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Leases) != 1 || snap.Leases[0].ID != created.ID {
		t.Fatalf("snapshot leases = %+v, want lease %s", snap.Leases, created.ID)
	}

	backend.fenced = true
	if _, err := reopened.Snapshot(); !errors.Is(err, ErrFenced) {
		t.Fatalf("Snapshot after fencing error = %v, want ErrFenced", err)
	}
	if err := reopened.CheckWritable(); !errors.Is(err, ErrFenced) {
		t.Fatalf("CheckWritable after fencing error = %v, want ErrFenced", err)
	}
}

func TestBackendUnknownOutcomeDoesNotClaimCommit(t *testing.T) {
	backend := &fakeSnapshotBackend{}
	store, err := OpenStoreWithBackend(backend)
	if err != nil {
		t.Fatalf("OpenStoreWithBackend: %v", err)
	}
	backend.unknown = true
	card := model.Card{ID: "gpu-0", Node: "node-a", SliceCount: 1, MemoryMiB: 1024, MeasuredFreeMiB: 1024, DeclaredFreeMiB: 1024}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 512, Tenant: "t"}
	_, _, err = store.AdmitWithOptions(pod, model.Placement{CardID: "gpu-0", Node: "node-a"}, card, 1000, CreateOptions{})
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Admit error = %v, want ErrOutcomeUnknown", err)
	}
	if backend.exists {
		t.Fatal("unknown outcome changed backend state")
	}
	backend.unknown = false
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot after unknown outcome: %v", err)
	}
	if len(snap.Leases) != 0 {
		t.Fatalf("leases after unknown outcome = %+v, want none", snap.Leases)
	}
}

func TestBackendCASConflictIsStaleRevision(t *testing.T) {
	backend := &fakeSnapshotBackend{data: []byte(`{"version":1,"leases":[]}`), exists: true, rev: 4}
	if _, err := backend.CompareAndSwap(3, []byte(`{"version":1,"leases":[]}`)); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("CAS conflict error = %v, want ErrStaleRevision", err)
	}
	if !bytes.Equal(backend.data, []byte(`{"version":1,"leases":[]}`)) {
		t.Fatal("CAS conflict changed data")
	}
}
