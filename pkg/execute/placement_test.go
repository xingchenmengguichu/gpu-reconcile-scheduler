package execute

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestExecutorRejectsPlacementNodeMismatch(t *testing.T) {
	dir := directory.New([]model.Card{{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}})
	exec := &Executor{Directory: dir, Leases: lease.New()}
	bad := model.Placement{Node: "node-b", CardID: "card-a"}
	if l := exec.Bind(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, bad, 1000); l.ID != "" {
		t.Fatalf("Bind accepted mismatched node: %+v", l)
	}
	if l := exec.Reserve(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, bad, 1000); l.ID != "" {
		t.Fatalf("Reserve accepted mismatched node: %+v", l)
	}
	card, _ := dir.Card("card-a")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 4096 || card.MeasuredFreeMiB != 4096 {
		t.Fatalf("mismatched placements mutated card: %+v", card)
	}
	if len(exec.Leases.List()) != 0 {
		t.Fatalf("mismatched placements created leases: %+v", exec.Leases.List())
	}
	if l := exec.Bind(model.Pod{ID: "pod-3", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-a", CardID: "card-a"}, 1000); l.ID == "" {
		t.Fatal("matching placement was rejected")
	}
}

func TestRestoreFromJournalRejectsPlacementNodeMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(
		model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000,
	); err != nil {
		t.Fatal(err)
	}
	fresh := []model.Card{{
		ID: "card-a", Node: "node-b", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}}
	if _, _, _, err := RestoreFromJournal(path, fresh, 2000, 0); err == nil || !strings.Contains(err.Error(), "node") {
		t.Fatalf("RestoreFromJournal error = %v, want node mismatch", err)
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("failed restore mutated journal: %+v", leases)
	}
}
