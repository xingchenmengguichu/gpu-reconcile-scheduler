package execute

import (
	"context"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func newLoopExecutor(card model.Card) *Executor {
	dir := directory.New([]model.Card{card})
	return &Executor{
		Directory: dir,
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}
}

func TestReclaimerStepReclaimsIdleLeaseAndCallsHook(t *testing.T) {
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000}
	exec := newLoopExecutor(card)
	created := exec.Bind(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, model.Placement{Node: "node-a", CardID: "card-a"}, 1000)
	if created.ID == "" {
		t.Fatal("bind failed")
	}
	var hooked []model.Lease
	reclaimer := Reclaimer{
		Executor:        exec,
		IdleAfterMillis: 500,
		Now:             func() int64 { return 2000 },
		OnReclaim:       func(leases []model.Lease) { hooked = leases },
	}
	reclaimed := reclaimer.Step()
	if len(reclaimed) != 1 || reclaimed[0].ID != created.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("reclaimed = %+v", reclaimed)
	}
	if len(hooked) != 1 || hooked[0].ID != created.ID {
		t.Fatalf("hook = %+v", hooked)
	}
	if lease, ok := exec.Leases.Get(created.ID); !ok || lease.State != model.LeaseExpired {
		t.Fatalf("lease after reclaim = %+v", lease)
	}
	if got, ok := exec.Directory.Card("card-a"); !ok || got.UsedSlices != 0 || got.DeclaredFreeMiB != 4096 {
		t.Fatalf("card after reclaim = %+v", got)
	}

	// A second step uses the supplied clock and finds nothing left to reclaim.
	reclaimer.Now = func() int64 { return 3000 }
	if again := reclaimer.Step(); len(again) != 0 {
		t.Fatalf("second step reclaimed %+v", again)
	}
}

func TestReclaimerStepNoOpsOnInvalidConfig(t *testing.T) {
	if got := (Reclaimer{}).Step(); len(got) != 0 {
		t.Fatalf("nil executor step = %+v", got)
	}
	exec := newLoopExecutor(model.Card{ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 1024})
	if got := (Reclaimer{Executor: exec, IdleAfterMillis: -1}).Step(); len(got) != 0 {
		t.Fatalf("negative idle window step = %+v", got)
	}
}

func TestReclaimerRunValidatesConfigAndStopsOnCancel(t *testing.T) {
	exec := newLoopExecutor(model.Card{ID: "card-a", Node: "node-a", SliceCount: 1, MemoryMiB: 1024})
	if err := (Reclaimer{IdleAfterMillis: 1}).Run(context.Background(), time.Second); err == nil {
		t.Fatal("nil executor should fail validation")
	}
	if err := (Reclaimer{Executor: exec, IdleAfterMillis: -1}).Run(context.Background(), time.Second); err == nil {
		t.Fatal("negative idle window should fail validation")
	}
	if err := (Reclaimer{Executor: exec, IdleAfterMillis: 1}).Run(context.Background(), 0); err == nil {
		t.Fatal("non-positive interval should fail validation")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (Reclaimer{Executor: exec, IdleAfterMillis: 1}).Run(ctx, time.Hour); err != nil {
		t.Fatalf("cancelled Run error = %v", err)
	}
}
