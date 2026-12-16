package lease

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreOperationTimeoutBoundsWriterLockWait(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOperationTimeout(30 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := store.OperationTimeout(); got != 30*time.Millisecond {
		t.Fatalf("OperationTimeout = %s, want 30ms", got)
	}
	release, err := TryLockWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = store.Snapshot()
	if !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("Snapshot while lock held err = %v, want ErrWriterBusy", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("bounded Snapshot took %s", elapsed)
	}
	if _, err := store.Reclaim(1000, 0); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("Reclaim while lock held err = %v, want ErrWriterBusy", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Snapshot(); err != nil {
		t.Fatalf("Snapshot after release: %v", err)
	}
	if err := store.SetOperationTimeout(0); err != nil {
		t.Fatal(err)
	}
	if got := store.OperationTimeout(); got != 0 {
		t.Fatalf("cleared OperationTimeout = %s, want 0", got)
	}
}

func TestStoreOperationTimeoutBoundsStoreMutexWait(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOperationTimeout(20 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	_, err = store.Snapshot()
	store.mu.Unlock()
	if !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("Snapshot with held store mutex err = %v, want ErrWriterBusy", err)
	}
}

func TestStoreOperationTimeoutRejectsNegative(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOperationTimeout(-time.Millisecond); err == nil {
		t.Fatal("SetOperationTimeout accepted a negative timeout")
	}
}
