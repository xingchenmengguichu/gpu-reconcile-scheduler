package preempt

import (
	"reflect"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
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
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1},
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
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, RestartCost: 5, MemoryMiB: 4096, Slices: 1},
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
		Card: testCard(1024, 6, 2),
		Victims: []Victim{
			{LeaseID: "lease-2", CardID: "card-0", Priority: 2, RestartCost: 1, MemoryMiB: 1024, Slices: 1},
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, RestartCost: 9, MemoryMiB: 2048, Slices: 0},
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
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 1024, Slices: 1},
			{LeaseID: "lease-2", CardID: "card-0", Priority: 2, MemoryMiB: 1024, Slices: 1},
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
			{LeaseID: "lease-b", CardID: "card-0", Priority: 2, RestartCost: 1, MemoryMiB: 2048, Slices: 1},
			{LeaseID: "lease-a", CardID: "card-0", Priority: 2, RestartCost: 1, MemoryMiB: 2048, Slices: 1},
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
			{LeaseID: "lease-expensive", CardID: "card-0", Priority: 2, RestartCost: 0, MemoryMiB: 4096, Slices: 1},
			{LeaseID: "lease-low", CardID: "card-0", Priority: 1, RestartCost: 100, MemoryMiB: 4096, Slices: 1},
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
			{LeaseID: "lease-a", CardID: "card-0", Priority: 1, RestartCost: 1, MemoryMiB: 2048, Slices: 1},
			{LeaseID: "lease-z", CardID: "card-0", Priority: 1, RestartCost: 1, MemoryMiB: 4096, Slices: 1},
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

func TestIgnoresInvalidVictims(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "", Priority: 1, MemoryMiB: 4096, Slices: 1},
			{LeaseID: "lease-negative", Priority: 1, MemoryMiB: -1, Slices: 1},
		},
	})
	if plan.Feasible {
		t.Fatalf("invalid victims should not make the plan feasible: %+v", plan)
	}
}

func TestRejectsDuplicateVictimLeaseIDs(t *testing.T) {
	cases := map[string][]Victim{
		"both selectable": {
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 2048},
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 2048},
		},
		"first protected": {
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Protection: Never},
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096},
		},
		"first filtered card": {
			{LeaseID: "lease-1", CardID: "card-1", Priority: 1, MemoryMiB: 4096},
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096},
		},
	}
	for name, victims := range cases {
		t.Run(name, func(t *testing.T) {
			plan := Plan(Request{
				Pod:     model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
				Card:    testCard(0, 4, 0),
				Victims: victims,
			})
			if plan.Feasible || plan.Reason != ReasonInvalidRequest {
				t.Fatalf("duplicate victims plan = %+v, want invalid_request", plan)
			}
			if len(plan.Order) != 0 {
				t.Fatalf("duplicate victims returned order %v", plan.Order)
			}
		})
	}
}

func TestRequiresExplicitVictimCard(t *testing.T) {
	unknown := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", Priority: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if unknown.Feasible {
		t.Fatalf("a victim with no card must not be credited to the target card: %+v", unknown)
	}
	known := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if !known.Feasible {
		t.Fatalf("a victim on the target card should be feasible: %+v", known)
	}
}

func TestRejectsVictimAboveCardCapacity(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 1 << 40, Slices: 1},
		},
	})
	if plan.Feasible {
		t.Fatalf("a victim larger than the card must be ignored: %+v", plan)
	}
}

func TestRejectsRequestAboveCardCapacity(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 9000},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if plan.Feasible || plan.Reason != ReasonInsufficientAfterPreemption {
		t.Fatalf("a request larger than the card must be infeasible: %+v", plan)
	}
}

func TestExplicitZeroPriorityDoesNotPreemptEqualPriority(t *testing.T) {
	plan := Plan(Request{
		Pod:         model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card:        testCard(0, 4, 0),
		PrioritySet: true,
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 0, MemoryMiB: 4096, Slices: 1},
		},
	})
	if plan.Feasible {
		t.Fatalf("an explicit priority-0 preemptor must not displace an equal-priority victim: %+v", plan)
	}

	negative := Plan(Request{
		Pod:         model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card:        testCard(0, 4, 0),
		PrioritySet: true,
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: -1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if !negative.Feasible {
		t.Fatalf("a priority-0 preemptor may displace a negative-priority victim: %+v", negative)
	}
}

func TestDoesNotPreemptEqualOrHigherPriority(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096, Priority: 5},
		Card: testCard(0, 4, 0),
		Victims: []Victim{
			{LeaseID: "lease-equal", CardID: "card-0", Priority: 5, MemoryMiB: 4096, Slices: 1},
			{LeaseID: "lease-higher", CardID: "card-0", Priority: 6, MemoryMiB: 4096, Slices: 1},
		},
	})
	if plan.Feasible {
		t.Fatalf("equal or higher priority victims must not be preempted: %+v", plan)
	}
}

func TestGateDisabledIgnoresMarginButNotStale(t *testing.T) {
	card := testCard(0, 4, 0)
	fresh := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: card,
		Gate: reconcile.Gate{Disabled: true, MarginMiB: 512},
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if !fresh.Feasible {
		t.Fatalf("disabled gate should ignore margin for a fresh card: %+v", fresh)
	}
	card.Stale = true
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 4096},
		Card: card,
		Gate: reconcile.Gate{Disabled: true, MarginMiB: 512},
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if plan.Feasible || plan.Reason != ReasonStale {
		t.Fatalf("disabled gate must not plan stale cards that execution rejects: %+v", plan)
	}
}

func TestAlreadyFitsDeclaredShortfall(t *testing.T) {
	card := testCard(4096, 4, 0)
	card.DeclaredFreeMiB = 1024
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		Card: card,
	})
	if plan.Feasible || plan.Reason != ReasonWouldFailGate {
		t.Fatalf("already-fits declared shortfall plan = %+v", plan)
	}
}

func TestRejectsStaleCard(t *testing.T) {
	card := testCard(0, 4, 0)
	card.Stale = true
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Card: card,
		Gate: reconcile.Gate{MarginMiB: 512, MaxAgeMillis: 10_000, NowMillis: 10_000},
		Victims: []Victim{
			{LeaseID: "lease-1", CardID: "card-0", Priority: 1, MemoryMiB: 4096, Slices: 1},
		},
	})
	if plan.Feasible || plan.Reason != ReasonStale {
		t.Fatalf("stale card plan = %+v", plan)
	}
}
