package lease

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestTakeoverRestoresStateOnSaveFailure(t *testing.T) {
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
	// Another writer advances the journal after candidate opened it.
	if _, err := writer.Admit(model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024}, placement, card, 2000); err != nil {
		t.Fatal(err)
	}

	previous := journalRename
	journalRename = func(string, string) error { return errors.New("injected rename failure") }
	_, err = candidate.Takeover()
	journalRename = previous
	if err == nil {
		t.Fatal("Takeover succeeded despite save failure")
	}
	if candidate.Epoch() != 0 || candidate.Revision() != 1 {
		t.Fatalf("failed takeover leaked metadata: epoch=%d revision=%d", candidate.Epoch(), candidate.Revision())
	}
	leases := candidate.Manager().List()
	if len(leases) != 1 || leases[0].PodID != "pod-1" {
		t.Fatalf("failed takeover leaked reloaded leases: %+v", leases)
	}
	epoch, err := candidate.Takeover()
	if err != nil {
		t.Fatalf("retry takeover: %v", err)
	}
	if epoch != 1 || len(candidate.Manager().List()) != 2 {
		t.Fatalf("retry takeover epoch=%d leases=%+v", epoch, candidate.Manager().List())
	}
}
