package lease

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestStoreRejectsOlderRevisionSameEpoch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	if _, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1_000); err != nil {
		t.Fatal(err)
	}
	older, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2_000); err != nil {
		t.Fatal(err)
	}
	if store.Revision() != 2 {
		t.Fatalf("revision = %d, want 2", store.Revision())
	}
	if err := os.WriteFile(path, older, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Snapshot(); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("Snapshot after offline rollback err = %v, want ErrStaleRevision", err)
	}
	if err := store.Reload(); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("Reload after offline rollback err = %v, want ErrStaleRevision", err)
	}
	if _, err := store.Takeover(); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("Takeover after offline rollback err = %v, want ErrStaleRevision", err)
	}
	if store.Revision() != 2 || len(store.Manager().List()) != 2 {
		t.Fatalf("failed reload mutated store: revision=%d leases=%d", store.Revision(), len(store.Manager().List()))
	}
	// A fresh process may intentionally start from a restored older journal.
	fresh, err := OpenStore(path)
	if err != nil {
		t.Fatalf("fresh OpenStore after offline restore: %v", err)
	}
	if fresh.Revision() != 1 || len(fresh.Manager().List()) != 1 {
		t.Fatalf("fresh store revision=%d leases=%d, want 1/1", fresh.Revision(), len(fresh.Manager().List()))
	}
}

func TestOpenStoreRejectsIncompleteRestoreMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	marker := RestoreMarkerPath(path)
	if err := os.WriteFile(marker, []byte("restore-in-progress\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); err == nil {
		t.Fatal("OpenStore accepted a journal with an incomplete restore marker")
	}
	if err := (&Journal{Path: path}).Save(nil); err == nil {
		t.Fatal("Journal.Save accepted a journal with an incomplete restore marker")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); err != nil {
		t.Fatalf("OpenStore after marker removal: %v", err)
	}
}
