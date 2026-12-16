package preempt

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestExecuteRejectsForgedCardBeforeEviction(t *testing.T) {
	tx := newPreemptFixture(t)
	req := tx.req
	// The caller claims a huge card that does not match the directory's real
	// 4096 MiB card, and asks for more memory than the real card can ever hold.
	req.Card = model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4,
		MemoryMiB: 1 << 60, DeclaredFreeMiB: 1 << 60, MeasuredFreeMiB: 1 << 60,
	}
	req.Pod = model.Pod{ID: "incoming-huge", Slices: 1, MemoryMiB: 1 << 50}
	plan := VictimPlan{Order: []string{tx.v1.ID, tx.v2.ID}, Feasible: true}
	evictions := 0
	hooks := ExecutionHooks{
		Evict: func(*execute.Executor, string, int64) bool {
			evictions++
			return true
		},
	}
	if _, err := ExecuteWithHooks(tx.exec, req, plan, tx.placement, 100, hooks); !errors.Is(err, ErrNotFeasible) {
		t.Fatalf("forged card preflight err = %v, want ErrNotFeasible", err)
	}
	if evictions != 0 {
		t.Fatalf("forged card preflight executed %d eviction(s), want 0", evictions)
	}
	assertPreemptUnchanged(t, tx)
}

func TestExecuteRejectsDuplicateRequestVictims(t *testing.T) {
	tx := newPreemptFixture(t)
	req := tx.req
	req.Victims = append(append([]Victim(nil), tx.req.Victims...), tx.req.Victims[0])
	if _, err := Execute(tx.exec, req, tx.plan, tx.placement, 100); !errors.Is(err, ErrInvalidVictim) {
		t.Fatalf("duplicate request victim err = %v, want ErrInvalidVictim", err)
	}
	assertPreemptUnchanged(t, tx)
}

func TestPlanRejectsOverflowingCardInventory(t *testing.T) {
	cases := []model.Card{
		{ID: "card-0", MemoryMiB: 4096, SliceCount: 4, UsedSlices: 0, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096},
		{ID: "card-0", MemoryMiB: 4096, SliceCount: 4, UsedSlices: 0, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096},
	}
	for _, card := range cases {
		plan := Plan(Request{
			Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
			Card: card,
		})
		if plan.Feasible || plan.Reason != ReasonInvalidRequest {
			t.Fatalf("card %+v plan = %+v, want invalid_request", card, plan)
		}
	}
}
