package lease

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestAdmitRejectsPlacementNodeMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-b", CardID: "card-a"}
	_, err = store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if !errors.Is(err, ErrCapacity) || !strings.Contains(err.Error(), "node") {
		t.Fatalf("Admit error = %v, want node mismatch ErrCapacity", err)
	}
	if len(store.Manager().List()) != 0 || store.Revision() != 0 {
		t.Fatalf("rejected admission mutated state: leases=%+v revision=%d", store.Manager().List(), store.Revision())
	}
	if _, err := store.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000); err != nil {
		t.Fatalf("matching placement failed: %v", err)
	}
}
