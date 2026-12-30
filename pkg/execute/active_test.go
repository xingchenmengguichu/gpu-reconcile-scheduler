package execute

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRestoreFromJournalActiveNeverReclaimsActive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	active, err := store.Admit(model.Pod{ID: "pod-active", PodUID: "pod-uid-active", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.Reserve(model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}

	// The sample predates both leases so restore overlays both in the directory.
	freshCards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 500,
	}}
	exec, restoredStore, reclaimed, err := RestoreFromJournal(path, freshCards, 10_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != pending.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("active restore reclaimed = %+v, want only pending lease", reclaimed)
	}
	if !exec.RequireTerminalEvidence || !restoredStore.RequireTerminalEvidence() {
		t.Fatal("active restore did not enable terminal evidence enforcement")
	}
	current, ok := exec.Leases.Get(active.ID)
	if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
		t.Fatalf("active lease after restore = %+v ok=%v, want active", current, ok)
	}
	directoryCard, _ := exec.Directory.Card("card-0")
	if directoryCard.UsedSlices != 1 || directoryCard.DeclaredFreeMiB != 3072 || directoryCard.MeasuredFreeMiB != 3072 {
		t.Fatalf("post-restore directory = %+v, want only active lease occupied", directoryCard)
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.RequireTerminalEvidence() {
		t.Fatal("post-restore journal did not persist strict terminal evidence policy")
	}

	if exec.Complete(active.ID, 20_000) {
		t.Fatal("active Complete succeeded without terminal evidence")
	}
	if exec.Abort(active.ID, "failed", 20_000) {
		t.Fatal("active Abort succeeded without terminal evidence")
	}
	if exec.Evict(active.ID, "evicted", 20_000) {
		t.Fatal("active Evict succeeded without terminal evidence")
	}
	if got := exec.Reclaim(100_000, 1); len(got) != 0 {
		t.Fatalf("active Reclaim expired active lease: %+v", got)
	}
	service := &RecoveryService{Executor: exec, Store: restoredStore, IdleAfterMillis: 1}
	if got, err := service.ReclaimOnce(100_000); err != nil || len(got) != 0 {
		t.Fatalf("RecoveryService reclaimed active lease: %+v err=%v", got, err)
	}
	completed, err := exec.CompleteWithEvidence(active.ID, 20_000, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1200, DeviceReleasedAtMillis: 1500,
		LeaseID: active.ID, PodUID: "pod-uid-active", CardID: active.Placement.CardID, Node: active.Placement.Node,
	})
	if err != nil || !completed {
		t.Fatalf("active CompleteWithEvidence = %v err=%v, want true nil", completed, err)
	}
}

func TestRestoreFromJournalActiveRequiresFreshCards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 900,
	}
	stale := card
	stale.Stale = true
	future := card
	future.MeasuredAtMillis = 3000
	missing := card
	missing.MeasuredAtMillis = 0
	for _, testCase := range []struct {
		name      string
		cards     []model.Card
		nowMillis int64
	}{
		{name: "stale flag", cards: []model.Card{stale}, nowMillis: 1000},
		{name: "future timestamp", cards: []model.Card{future}, nowMillis: 2000},
		{name: "missing timestamp", cards: []model.Card{missing}, nowMillis: 1000},
		{name: "non-positive clock", cards: []model.Card{card}, nowMillis: 0},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, _, _, err := RestoreFromJournalActive(path, testCase.cards, testCase.nowMillis, 0); err == nil {
				t.Fatalf("RestoreFromJournalActive accepted %s", testCase.name)
			}
		})
	}
}

func TestRestoreFromJournalActiveKeepsUnboundActiveAndFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	active, err := store.Admit(model.Pod{ID: "pod-legacy-active", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	freshCards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 500,
	}}
	exec, restoredStore, reclaimed, err := RestoreFromJournal(path, freshCards, 10_000, 5_000)
	if err != nil {
		t.Fatalf("RestoreFromJournal with unbound legacy active lease: %v", err)
	}
	if len(reclaimed) != 0 {
		t.Fatalf("active restore reclaimed %+v, want active lease kept", reclaimed)
	}
	current, ok := restoredStore.Manager().Get(active.ID)
	if !ok || current.State != model.LeaseActive || current.PodUID != "" {
		t.Fatalf("restored unbound active lease = %+v ok=%v, want active without pod_uid", current, ok)
	}
	directoryCard, _ := exec.Directory.Card("card-0")
	if directoryCard.UsedSlices != 1 || directoryCard.DeclaredFreeMiB != 3072 {
		t.Fatalf("post-restore directory = %+v, want unbound active lease occupied", directoryCard)
	}
	if got := exec.Reclaim(100_000, 1); len(got) != 0 {
		t.Fatalf("active Reclaim expired unbound active lease: %+v", got)
	}
	if completed, err := exec.CompleteWithEvidence(active.ID, 20_000, lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: 1500, PodGoneAtMillis: 1200, DeviceReleasedAtMillis: 1500,
		LeaseID: active.ID, PodUID: "pod-uid-late", CardID: "card-0", Node: "node-0",
	}); completed || !errors.Is(err, lease.ErrInvalidTerminalEvidence) {
		t.Fatalf("CompleteWithEvidence on unbound active lease = %v err=%v, want false ErrInvalidTerminalEvidence", completed, err)
	}
	if current, ok := restoredStore.Manager().Get(active.ID); !ok || current.State != model.LeaseActive {
		t.Fatalf("unbound active lease terminalized: %+v ok=%v", current, ok)
	}
}
