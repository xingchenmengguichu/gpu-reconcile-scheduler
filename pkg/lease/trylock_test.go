package lease

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestTryLockWriterDetectsBusyAndReleases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	release, err := TryLockWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLockWriter(path); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("second TryLockWriter err = %v, want ErrWriterBusy", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	again, err := TryLockWriter(path)
	if err != nil {
		t.Fatalf("TryLockWriter after release: %v", err)
	}
	if err := again(); err != nil {
		t.Fatal(err)
	}
	if _, err := TryLockWriter(""); err == nil {
		t.Fatal("TryLockWriter accepted an empty path")
	}
}
