package execute

import (
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRestoreFromJournalRejectsOverflowingSnapshotCard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	max := int64(math.MaxInt64)
	card := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 1, UsedSlices: 0,
		MemoryMiB: max, DeclaredFreeMiB: max, MeasuredFreeMiB: max, MeasuredUsedMiB: 0,
	}
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	if _, err := store.Admit(
		model.Pod{ID: "pod-0", Slices: 0, MemoryMiB: 1}, placement, card, 1_000,
	); err != nil {
		t.Fatal(err)
	}
	// A snapshot that claims all memory is both free and used is inconsistent
	// and must fail closed rather than letting the overlay addition wrap.
	overflowing := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 1, UsedSlices: 0,
		MemoryMiB: max, DeclaredFreeMiB: max, MeasuredFreeMiB: max, MeasuredUsedMiB: max,
		MeasuredAtMillis: 500,
	}}
	_, _, _, err = RestoreFromJournal(path, overflowing, 3_000, 0)
	if err == nil {
		t.Fatal("restore accepted an overflowing snapshot card")
	}
	if !strings.Contains(err.Error(), "invalid card snapshot") {
		t.Fatalf("restore error = %v, want fail-closed card snapshot error", err)
	}
}
