package preempt

import (
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func testCard(measuredFreeMiB int64, sliceCount, usedSlices int) model.Card {
	return model.Card{
		ID: "card-0", Node: "node-0", SliceCount: sliceCount, UsedSlices: usedSlices,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: measuredFreeMiB,
	}
}

func TestAlreadyFits(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		Card: testCard(4096, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", Priority: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if !plan.Feasible || len(plan.Order) != 0 || plan.Reason != "" {
		t.Fatalf("plan = %+v, want feasible with no victims", plan)
	}
}

func TestOneVictimEnough(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(1024, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", Priority: 1, RestartCost: 5, MemoryMiB: 4096, Slices: 1},
		},
	})
	if !plan.Feasible {
		t.Fatalf("plan is infeasible: %+v", plan)
	}
	if want := []string{"lease-1"}; !reflect.DeepEqual(plan.Order, want) {
		t.Fatalf("order = %v, want %v", plan.Order, want)
	}
}

func TestNeedsTwoVictims(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 5, MemoryMiB: 4096},
		Card: testCard(1024, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-2", Priority: 2, RestartCost: 1, MemoryMiB: 1024, Slices: 1},
			{LeaseID: "lease-1", Priority: 1, RestartCost: 9, MemoryMiB: 2048, Slices: 0},
		},
	})
	if !plan.Feasible {
		t.Fatalf("plan is infeasible: %+v", plan)
	}
	if want := []string{"lease-1", "lease-2"}; !reflect.DeepEqual(plan.Order, want) {
		t.Fatalf("order = %v, want %v", plan.Order, want)
	}
}

func TestImpossible(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(1024, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", Priority: 1, MemoryMiB: 1024, Slices: 1},
			{LeaseID: "lease-2", Priority: 2, MemoryMiB: 1024, Slices: 1},
		},
	})
	if plan.Feasible {
		t.Fatalf("plan should be infeasible: %+v", plan)
	}
	if plan.Reason != ReasonInsufficientAfterPreemption {
		t.Fatalf("reason = %q, want %q", plan.Reason, ReasonInsufficientAfterPreemption)
	}
	if len(plan.Order) != 0 {
		t.Fatalf("infeasible plan returned an order: %v", plan.Order)
	}
}

func TestDeterministicOrder(t *testing.T) {
	request := Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 2, MemoryMiB: 4096},
		Card: testCard(0, 2, 0),
		Victims: []Victim{
			{LeaseID: "lease-b", Priority: 2, RestartCost: 1, MemoryMiB: 2048, Slices: 1},
			{LeaseID: "lease-a", Priority: 2, RestartCost: 1, MemoryMiB: 2048, Slices: 1},
		},
	}
	first := Plan(request)
	request.Victims[0], request.Victims[1] = request.Victims[1], request.Victims[0]
	second := Plan(request)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("plan depends on input order: %+v versus %+v", first, second)
	}
	if want := []string{"lease-a", "lease-b"}; !reflect.DeepEqual(first.Order, want) {
		t.Fatalf("order = %v, want %v", first.Order, want)
	}
}

func TestPriorityBeatsRestartCost(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-expensive", Priority: 2, RestartCost: 0, MemoryMiB: 4096, Slices: 1},
			{LeaseID: "lease-low", Priority: 1, RestartCost: 100, MemoryMiB: 4096, Slices: 1},
		},
	})
	if want := []string{"lease-low"}; !reflect.DeepEqual(plan.Order, want) {
		t.Fatalf("order = %v, want %v", plan.Order, want)
	}
}

func TestLargestReleaseTieBreak(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-a", Priority: 1, RestartCost: 1, MemoryMiB: 2048, Slices: 1},
			{LeaseID: "lease-z", Priority: 1, RestartCost: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if want := []string{"lease-z"}; !reflect.DeepEqual(plan.Order, want) {
		t.Fatalf("order = %v, want %v", plan.Order, want)
	}
}

func TestIgnoresVictimsOnOtherCards(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-other", CardID: "card-1", Priority: 1, MemoryMiB: 4096, Slices: 1},
			{LeaseID: "lease-local", CardID: "card-0", Priority: 2, MemoryMiB: 2048, Slices: 1},
		},
	})
	if want := []string{"lease-local"}; !reflect.DeepEqual(plan.Order, want) {
		t.Fatalf("order = %v, want %v", plan.Order, want)
	}
}
