package execute

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestExecutorWithoutRecorderIsSafe(t *testing.T) {
	dir := directory.New([]model.Card{{
		ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}})
	exec := &Executor{Directory: dir, Leases: lease.New()}
	l := exec.Bind(model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 1)
	if l.ID == "" {
		t.Fatal("Bind failed without a recorder")
	}
	if !exec.Evict(l.ID, "test", 2) {
		t.Fatal("Evict failed without a recorder")
	}
	card, _ := dir.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredUsedMiB != 0 {
		t.Fatalf("capacity was not released without a recorder: %+v", card)
	}
	r := exec.Reserve(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-0", CardID: "card-0"}, 3)
	if r.ID == "" || !exec.Unreserve(r.ID, 4) {
		t.Fatal("Reserve/Unreserve failed without a recorder")
	}
}

func TestRecoveryServiceRetentionUsesClockAndPrunesTombstones(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	created, _, err := store.AdmitWithOptions(pod, placement, card, 1000, lease.CreateOptions{RequestID: "retention-req", Caller: "scheduler-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(created.ID, 2000); err != nil {
		t.Fatal(err)
	}
	service := &RecoveryService{
		Executor:                &Executor{Directory: directory.New(nil), Leases: lease.New()},
		Store:                   store,
		TerminalRetentionMillis: 1000,
	}
	if _, err := service.ReclaimOnce(5000); err != nil {
		t.Fatalf("first retention pass: %v", err)
	}
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 5000, lease.CreateOptions{RequestID: "retention-req", Caller: "scheduler-a"}); !errors.Is(err, lease.ErrRequestCompacted) {
		t.Fatalf("tombstone not retained after first pass: %v", err)
	}
	if _, err := service.ReclaimOnce(6500); err != nil {
		t.Fatalf("second retention pass: %v", err)
	}
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 7000, lease.CreateOptions{RequestID: "retention-req", Caller: "scheduler-a"}); err != nil {
		t.Fatalf("retained tombstone was not pruned with the service clock: %v", err)
	}
}
