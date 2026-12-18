package preempt

import (
	"errors"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestPreemptPlanStrictFormPolicy(t *testing.T) {
	emptyWhole := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
	}
	partial := model.Pod{ID: "partial", Slices: 2, MemoryMiB: 4096}
	plan := Plan(Request{
		Pod: partial, Card: emptyWhole, FormPolicy: feasibility.FormPolicyStrict,
		Gate: reconcile.Gate{MarginMiB: 0},
	})
	if plan.Feasible || plan.Reason != ReasonFormPolicy {
		t.Fatalf("partial whole plan = %+v, want form_policy", plan)
	}
	legacy := Plan(Request{Pod: partial, Card: emptyWhole, Gate: reconcile.Gate{MarginMiB: 0}})
	if !legacy.Feasible {
		t.Fatalf("legacy partial whole plan = %+v, want feasible", legacy)
	}

	occupied := emptyWhole
	occupied.UsedSlices = 4
	occupied.DeclaredFreeMiB = 0
	occupied.MeasuredFreeMiB = 0
	occupied.MeasuredUsedMiB = 8192
	full := model.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	victim := Victim{LeaseID: "lease-1", PodID: "old", CardID: "card-a", MemoryMiB: 8192, Slices: 4}
	reclaimed := Plan(Request{
		Pod: full, Card: occupied, Victims: []Victim{victim},
		FormPolicy: feasibility.FormPolicyStrict,
		Gate:       reconcile.Gate{MarginMiB: 0},
	})
	if !reclaimed.Feasible || len(reclaimed.Order) != 1 || reclaimed.Order[0] != "lease-1" {
		t.Fatalf("full-card preempt plan = %+v, want victim order", reclaimed)
	}
}

func TestPreemptExecuteStrictFormPolicyRejectsPartial(t *testing.T) {
	card := model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1000,
	}
	dir := directory.New([]model.Card{card})
	exec := &execute.Executor{Directory: dir, Leases: lease.New()}
	req := Request{
		Pod:        model.Pod{ID: "partial", Slices: 2, MemoryMiB: 4096},
		Card:       card,
		Gate:       reconcile.Gate{MarginMiB: 0},
		FormPolicy: feasibility.FormPolicyStrict,
	}
	_, err := Execute(exec, req, VictimPlan{Feasible: true}, model.Placement{Node: "node-a", CardID: "card-a"}, 100)
	if !errors.Is(err, ErrNotFeasible) || !strings.Contains(err.Error(), feasibility.ReasonFormPolicy) {
		t.Fatalf("strict execute err = %v, want form_policy not feasible", err)
	}
	got, _ := dir.Card("card-a")
	if got.UsedSlices != 0 || got.DeclaredFreeMiB != 8192 {
		t.Fatalf("rejected execute mutated card: %+v", got)
	}
}
