package execute

import (
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRestoreFromJournalDoesNotDoubleCountSnapshotActiveLease(t *testing.T) {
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
	if _, err := store.Admit(
		model.Pod{ID: "pod-active", Slices: 1, MemoryMiB: 1024}, placement, card, 1_000,
	); err != nil {
		t.Fatal(err)
	}
	// A fresh sample taken after the lease started already reflects that usage.
	snapshotCards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		UsedSlices: 1, DeclaredFreeMiB: 3072, MeasuredFreeMiB: 3072, MeasuredUsedMiB: 1024,
		MeasuredAtMillis: 2_000,
	}}
	exec, _, reclaimed, err := RestoreFromJournal(path, snapshotCards, 3_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 0 {
		t.Fatalf("reclaimed = %+v, want none", reclaimed)
	}
	restoredCard, _ := exec.Directory.Card("card-0")
	if restoredCard.UsedSlices != 1 || restoredCard.DeclaredFreeMiB != 3072 || restoredCard.MeasuredFreeMiB != 3072 {
		t.Fatalf("post-restore directory = %+v; snapshot usage was double-counted", restoredCard)
	}
}

func TestRestoreFromJournalOverlaysLeaseActivatedAfterSample(t *testing.T) {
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
	reserved, err := store.Reserve(
		model.Pod{ID: "pod-activated", Slices: 1, MemoryMiB: 1024}, placement, card, 1_000,
	)
	if err != nil {
		t.Fatal(err)
	}
	// T1 Reserve -> T2 sample -> T3 Activate. The sample predates activation,
	// so the active lease must still be overlaid after restore.
	if _, err := store.Activate(reserved.ID, 3_000); err != nil {
		t.Fatal(err)
	}
	snapshotCards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 2_000,
	}}
	exec, _, _, err := RestoreFromJournal(path, snapshotCards, 4_000, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	restoredCard, _ := exec.Directory.Card("card-0")
	if restoredCard.UsedSlices != 1 || restoredCard.DeclaredFreeMiB != 3072 || restoredCard.MeasuredFreeMiB != 3072 {
		t.Fatalf("post-restore directory = %+v; lease activated after sample was not overlaid", restoredCard)
	}
}

func TestRestoreFromJournalAlwaysOverlaysPendingLeases(t *testing.T) {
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
	if _, err := store.Reserve(
		model.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, placement, card, 1_000,
	); err != nil {
		t.Fatal(err)
	}
	// Pending reservations are not bound pods and therefore cannot appear in a
	// telemetry snapshot, even if the snapshot timestamp is newer.
	snapshotCards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 2_000,
	}}
	exec, _, _, err := RestoreFromJournal(path, snapshotCards, 3_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	restoredCard, _ := exec.Directory.Card("card-0")
	if restoredCard.UsedSlices != 1 || restoredCard.DeclaredFreeMiB != 3072 || restoredCard.MeasuredFreeMiB != 3072 {
		t.Fatalf("post-restore directory = %+v; pending lease was not overlaid", restoredCard)
	}
}

func TestRestoreFromJournalZeroIdleDisablesReclaim(t *testing.T) {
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
	live, err := store.Admit(
		model.Pod{ID: "pod-live", Slices: 1, MemoryMiB: 1024}, placement, card, 1_000,
	)
	if err != nil {
		t.Fatal(err)
	}
	snapshotCards := []model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 4096,
		UsedSlices: 1, DeclaredFreeMiB: 3072, MeasuredFreeMiB: 3072, MeasuredUsedMiB: 1024,
		MeasuredAtMillis: 2_000,
	}}
	exec, restoredStore, reclaimed, err := RestoreFromJournal(path, snapshotCards, 100_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 0 {
		t.Fatalf("zero idle reclaimed = %+v, want none", reclaimed)
	}
	if got, _ := exec.Leases.Get(live.ID); got.State != model.LeaseActive {
		t.Fatalf("lease after zero-idle restore = %+v, want active", got)
	}
	service := &RecoveryService{Executor: exec, Store: restoredStore, IdleAfterMillis: 0}
	if reclaimed, err := service.ReclaimOnce(100_000); err != nil || len(reclaimed) != 0 {
		t.Fatalf("ReclaimOnce with zero idle = %+v, err=%v, want none", reclaimed, err)
	}
	if got, _ := exec.Leases.Get(live.ID); got.State != model.LeaseActive {
		t.Fatalf("lease after zero-idle ReclaimOnce = %+v, want active", got)
	}
}
