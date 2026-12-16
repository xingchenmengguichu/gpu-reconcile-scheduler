package lease

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckWritableWithinTimesOutWhenWriterLockHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	release, err := TryLockWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = store.CheckWritableWithin(30 * time.Millisecond)
	if !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("CheckWritableWithin while lock held err = %v, want ErrWriterBusy", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("bounded probe took %s", elapsed)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckWritableWithin(time.Second); err != nil {
		t.Fatalf("CheckWritableWithin after release: %v", err)
	}
}

func TestCheckWritableWithinTimesOutOnStoreMutex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	err = store.CheckWritableWithin(20 * time.Millisecond)
	store.mu.Unlock()
	if !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("CheckWritableWithin with held mutex err = %v, want ErrWriterBusy", err)
	}
}

func TestCheckWritableWithinDetectsCorruptJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckWritableWithin(time.Second); err == nil {
		t.Fatal("CheckWritableWithin accepted a corrupt journal")
	}
}
