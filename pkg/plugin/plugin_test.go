package plugin

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func newPlugin(cards []model.Card) (*Plugin, *directory.Directory, *lease.Manager) {
	dir := directory.New(cards)
	leases := lease.New()
	return &Plugin{
		Directory: dir,
		Executor: &execute.Executor{
			Directory: dir,
			Leases:    leases,
			Recorder:  &evaluate.Recorder{},
		},
		Gate:    reconcile.Gate{MarginMiB: 512, MaxAgeMillis: 10_000, NowMillis: 1000},
		Checker: feasibility.Checker{},
		Scorer:  scoring.Scorer{Weights: scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5}},
	}, dir, leases
}

func TestFilter(t *testing.T) {
	p, _, _ := newPlugin(nil)
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	fresh := model.Card{ID: "fresh", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000}
	old := model.Card{ID: "old", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 0}
	ids, reason := p.Filter(pod, []model.Card{fresh, old}, 20_000)
	if len(ids) != 0 || reason != reconcile.ReasonStale {
		t.Fatalf("unexpected filter result: ids=%v reason=%q", ids, reason)
	}
	ids, reason = p.Filter(pod, []model.Card{fresh}, 1000)
	if len(ids) != 1 || ids[0] != "fresh" || reason != "" {
		t.Fatalf("unexpected filter result: ids=%v reason=%q", ids, reason)
	}
}

func TestReservePreBindBind(t *testing.T) {
	card := model.Card{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000}
	p, dir, _ := newPlugin([]model.Card{card})
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024, Tenant: "a"}

	l, err := p.Reserve(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if l.State != model.LeasePending {
		t.Fatalf("state = %s, want pending", l.State)
	}
	got, _ := dir.Card("card-0")
	if got.DeclaredFreeMiB != 7168 {
		t.Fatalf("reserve did not hold capacity: %+v", got)
	}

	called := false
	p.BindFunc = func(model.Pod, model.Placement) error {
		called = true
		return nil
	}
	if err := p.PreBind(l.ID, 1000); err != nil {
		t.Fatal(err)
	}
	if err := p.Bind(pod, l.Placement); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("bind function was not called")
	}
	if !p.Executor.Complete(l.ID, 1000) {
		t.Fatal("complete should succeed")
	}
	got, _ = dir.Card("card-0")
	if got.DeclaredFreeMiB != 8192 {
		t.Fatalf("complete did not return capacity: %+v", got)
	}
}

func TestUnreserve(t *testing.T) {
	card := model.Card{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000}
	p, dir, leases := newPlugin([]model.Card{card})
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l, err := p.Reserve(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Unreserve(l.ID, 1000); err != nil {
		t.Fatal(err)
	}
	got, _ := dir.Card("card-0")
	if got.DeclaredFreeMiB != 8192 {
		t.Fatalf("unreserve did not return capacity: %+v", got)
	}
	if lease, ok := leases.Get(l.ID); !ok || lease.State != model.LeaseFailed {
		t.Fatalf("unexpected lease: %+v ok=%v", lease, ok)
	}
	if err := p.Unreserve(l.ID, 1000); err == nil {
		t.Fatal("second unreserve must fail")
	}
}

func TestBindWithoutAdapter(t *testing.T) {
	p, _, _ := newPlugin(nil)
	if err := p.Bind(model.Pod{}, model.Placement{}); !errors.Is(err, ErrBindOwnedByScheduler) {
		t.Fatalf("bind error = %v", err)
	}
}

func TestReserveUnknownCard(t *testing.T) {
	p, _, _ := newPlugin(nil)
	if _, err := p.Reserve(model.Pod{}, model.Placement{CardID: "missing"}, 1000); !errors.Is(err, ErrUnknownCard) {
		t.Fatalf("reserve error = %v", err)
	}
}

func TestReclaimPending(t *testing.T) {
	card := model.Card{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000}
	p, dir, _ := newPlugin([]model.Card{card})
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l, err := p.Reserve(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Executor.Reclaim(10_000, 5_000); len(got) != 1 {
		t.Fatalf("pending lease was not reclaimed: %+v", got)
	}
	got, _ := dir.Card("card-0")
	if got.DeclaredFreeMiB != 8192 {
		t.Fatalf("reclaim did not return capacity: %+v", got)
	}
	if err := p.PreBind(l.ID, 10_000); err == nil {
		t.Fatal("expired pending lease must not activate")
	}
}

func TestBindFailureAbortReturnsCapacity(t *testing.T) {
	card := model.Card{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000}
	p, dir, _ := newPlugin([]model.Card{card})
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	l, err := p.Reserve(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	p.BindFunc = func(model.Pod, model.Placement) error { return errors.New("bind failed") }
	if err := p.PreBind(l.ID, 1000); err != nil {
		t.Fatal(err)
	}
	if err := p.Bind(pod, l.Placement); err == nil {
		t.Fatal("expected the bind callback to fail")
	}
	if err := p.Abort(l.ID, "bind failed", 1000); err != nil {
		t.Fatal(err)
	}
	got, _ := dir.Card("card-0")
	if got.DeclaredFreeMiB != 8192 || got.MeasuredFreeMiB != 8192 {
		t.Fatalf("abort did not return capacity: %+v", got)
	}
	if lease, _ := p.Executor.Leases.Get(l.ID); lease.State != model.LeaseFailed {
		t.Fatalf("aborted lease state = %s", lease.State)
	}
}
