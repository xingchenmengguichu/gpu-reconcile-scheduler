package execute

import (
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRestoreFromJournalReclaimsIdleAndKeepsLiveCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	placement := model.Placement{Node: "node-0", CardID: "card-0"}
	idleLease, err := store.Admit(
		model.Pod{ID: "pod-idle", Slices: 1, MemoryMiB: 1024}, placement, card, 1_000,
	)
	if err != nil {
		t.Fatal(err)
	}
	liveLease, err := store.Admit(
		model.Pod{ID: "pod-live", Slices: 1, MemoryMiB: 1024}, placement, card, 7_000,
	)
	if err != nil {
		t.Fatal(err)
	}

	freshCards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}}
	// Explicit legacy compatibility path: the active RestoreFromJournal never
	// timer-reclaims active leases.
	exec, _, reclaimed, err := RestoreFromJournalLegacy(path, freshCards, 10_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != idleLease.ID {
		t.Fatalf("reclaimed = %+v, want %s", reclaimed, idleLease.ID)
	}
	expired, _ := exec.Leases.Get(idleLease.ID)
	if expired.State != model.LeaseExpired || expired.EndMillis != 10_000 {
		t.Fatalf("idle lease after restore = %+v", expired)
	}
	live, _ := exec.Leases.Get(liveLease.ID)
	if live.State != model.LeaseActive {
		t.Fatalf("live lease after restore = %+v", live)
	}
	restoredCard, _ := exec.Directory.Card("card-0")
	if restoredCard.UsedSlices != 1 || restoredCard.DeclaredFreeMiB != 3072 || restoredCard.MeasuredFreeMiB != 3072 {
		t.Fatalf("post-reclaim directory = %+v; idle capacity was not returned", restoredCard)
	}
	if m := exec.Recorder.Metrics(); m.Reclaimed != 1 {
		t.Fatalf("reclaimed metric = %d, want 1", m.Reclaimed)
	}

	// The post-reclaim journal is saved and a third process sees the terminal
	// state without re-reclaiming or double-returning the capacity.
	third, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	thirdIdle, _ := third.Manager().Get(idleLease.ID)
	if thirdIdle.State != model.LeaseExpired || thirdIdle.EndMillis != 10_000 {
		t.Fatalf("persisted idle lease = %+v", thirdIdle)
	}
	thirdLive, _ := third.Manager().Get(liveLease.ID)
	if thirdLive.State != model.LeaseActive {
		t.Fatalf("persisted live lease = %+v", thirdLive)
	}
	next, err := third.Admit(
		model.Pod{ID: "pod-next", Slices: 1, MemoryMiB: 1024}, placement, card, 11_000,
	)
	if err != nil {
		t.Fatalf("admit after restored reclaim: %v", err)
	}
	if next.ID != "lease-3" {
		t.Fatalf("next lease = %q, want lease-3", next.ID)
	}
}

func TestRestoreFromJournalFailsClosedOnBadOccupancy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	card := model.Card{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 2048}
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(
		model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-0", CardID: "card-0"}, card, 1_000,
	); err != nil {
		t.Fatal(err)
	}

	missing := []model.Card{{
		ID: "card-other", Node: "node-0", SliceCount: 2, MemoryMiB: 2048,
		MeasuredAtMillis: 1_000,
	}}
	if _, _, _, err := RestoreFromJournal(path, missing, 2_000, 500); err == nil {
		t.Fatal("a restored lease on a missing card must fail closed")
	}
	short := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 512, MeasuredFreeMiB: 512, MeasuredAtMillis: 1_000,
	}}
	if _, _, _, err := RestoreFromJournal(path, short, 2_000, 500); err == nil {
		t.Fatal("a restored lease that does not fit the fresh card must fail closed")
	}
	if _, _, _, err := RestoreFromJournal(path, []model.Card{card}, 2_000, -1); err == nil {
		t.Fatal("a negative idle window must fail")
	}
}

func TestRestoreFromJournalMissingJournalIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "leases.json")
	cards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 500,
	}}
	exec, store, reclaimed, err := RestoreFromJournal(path, cards, 1_000, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 0 || len(exec.Leases.List()) != 0 {
		t.Fatalf("empty restore reclaimed=%v leases=%v", reclaimed, exec.Leases.List())
	}
	if lease := store.Manager().Acquire(model.Pod{ID: "pod-0", PodUID: "pod-uid-0", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-0", CardID: "card-0"}, 1_000); lease.ID == "" {
		t.Fatal("empty restore should accept a first acquisition")
	}
}
