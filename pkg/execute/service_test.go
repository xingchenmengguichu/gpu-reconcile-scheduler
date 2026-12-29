package execute

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRecoveryServiceReclaimOncePersistsAndCallsHook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	created, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	cards := []model.Card{{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000}}
	// Explicit legacy compatibility path for timer-based active reclaim.
	exec, restoredStore, initiallyReclaimed, err := RestoreFromJournalLegacy(path, cards, 1000, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if len(initiallyReclaimed) != 0 || restoredStore == nil {
		t.Fatalf("initial reclaim = %+v", initiallyReclaimed)
	}
	var hooked []model.Lease
	service := &RecoveryService{
		Executor:        exec,
		Store:           restoredStore,
		IdleAfterMillis: 5000,
		Now:             func() int64 { return 10000 },
		OnReclaim:       func(leases []model.Lease) { hooked = leases },
	}
	reclaimed, err := service.ReclaimOnce(10000)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != created.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("reclaimed = %+v", reclaimed)
	}
	if len(hooked) != 1 || hooked[0].ID != created.ID {
		t.Fatalf("hook = %+v", hooked)
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 1 || leases[0].State != model.LeaseExpired || leases[0].EndMillis != 10000 {
		t.Fatalf("persisted leases = %+v", leases)
	}
	again, err := service.ReclaimOnce(11000)
	if err != nil || len(again) != 0 {
		t.Fatalf("second reclaim = %+v, %v; want empty, nil", again, err)
	}
}

func TestRecoveryServiceReclaimOnceReportsSaveFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	if _, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000); err != nil {
		t.Fatal(err)
	}
	cards := []model.Card{{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000}}
	// Explicit legacy compatibility path for timer-based active reclaim.
	exec, restoredStore, _, err := RestoreFromJournalLegacy(path, cards, 1000, 60000)
	if err != nil {
		t.Fatal(err)
	}
	service := &RecoveryService{Executor: exec, Store: restoredStore, IdleAfterMillis: 5000}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := service.ReclaimOnce(10000)
	if err == nil || len(reclaimed) != 1 {
		t.Fatalf("reclaim with broken journal = %+v, %v; want one lease and error", reclaimed, err)
	}
}

func TestRecoveryServiceReclaimOnceCompactsTerminalLeases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	oldLease, err := store.Admit(model.Pod{ID: "pod-old", Slices: 1, MemoryMiB: 1024}, placement, card, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Manager().Release(oldLease.ID, model.LeaseReleased, 2000); !ok {
		t.Fatal("release old lease")
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	liveLease, err := store.Admit(model.Pod{ID: "pod-live", Slices: 1, MemoryMiB: 1024}, placement, card, 3000)
	if err != nil {
		t.Fatal(err)
	}
	cards := []model.Card{{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 3000}}
	exec, restoredStore, initiallyReclaimed, err := RestoreFromJournal(path, cards, 3000, 60000)
	if err != nil {
		t.Fatal(err)
	}
	if len(initiallyReclaimed) != 0 {
		t.Fatalf("initial reclaim = %+v", initiallyReclaimed)
	}
	service := &RecoveryService{
		Executor:                exec,
		Store:                   restoredStore,
		IdleAfterMillis:         60000,
		TerminalRetentionMillis: 5000,
	}
	reclaimed, err := service.ReclaimOnce(10000)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 0 {
		t.Fatalf("reclaimed = %+v, want none", reclaimed)
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	leases := reopened.Manager().List()
	if len(leases) != 1 || leases[0].ID != liveLease.ID || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after retention compaction = %+v, want live lease %s", leases, liveLease.ID)
	}
}

func TestRecoveryServiceValidationAndCancel(t *testing.T) {
	if _, err := (&RecoveryService{}).ReclaimOnce(1); err == nil {
		t.Fatal("nil service should fail validation")
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000}
	exec := newLoopExecutor(card)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	service := &RecoveryService{Executor: exec, Store: store, IdleAfterMillis: 1000}
	if _, err := service.ReclaimOnce(-1); err == nil {
		t.Fatal("negative nowMillis should fail")
	}
	if err := (&RecoveryService{Executor: exec, Store: store, IdleAfterMillis: -1}).Run(context.Background(), time.Second); err == nil {
		t.Fatal("negative idle window should fail")
	}
	if _, err := (&RecoveryService{Executor: exec, Store: store, IdleAfterMillis: 1000, TerminalRetentionMillis: -1}).ReclaimOnce(1); err == nil {
		t.Fatal("negative terminal retention should fail")
	}
	if err := service.Run(context.Background(), 0); err == nil {
		t.Fatal("non-positive interval should fail")
	}
	if err := (&RecoveryService{Executor: exec, Store: nil, IdleAfterMillis: 1}).Run(context.Background(), time.Second); err == nil {
		t.Fatal("nil store should fail")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := service.Run(ctx, time.Hour); err != nil {
		t.Fatalf("cancelled Run = %v, want nil", err)
	}
	if _, err := service.ReclaimOnce(1); err != nil {
		t.Fatalf("empty ReclaimOnce = %v", err)
	}
}
