package filelock

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestAcquireTryAcquireRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	lock, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if _, err := TryAcquire(path); !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("TryAcquire while held error = %v, want ErrWouldBlock", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	again, err := TryAcquire(path)
	if err != nil {
		t.Fatalf("TryAcquire after release: %v", err)
	}
	if err := again.Release(); err != nil {
		t.Fatalf("second Release: %v", err)
	}
	if _, err := Acquire(""); err == nil {
		t.Fatal("Acquire accepted empty lock path")
	}
	if _, err := TryAcquire(""); err == nil {
		t.Fatal("TryAcquire accepted empty lock path")
	}
	var nilLock *Lock
	if err := nilLock.Release(); err != nil {
		t.Fatalf("nil Release: %v", err)
	}
}
