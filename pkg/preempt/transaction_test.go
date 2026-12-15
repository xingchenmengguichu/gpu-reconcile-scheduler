package preempt

import (
	"errors"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newPreemptExecutor(t *testing.T) (*execute.Executor, *directory.Directory) {
	t.Helper()
	dir := directory.New([]model.Card{{
		ID: "card-a", Node: "node-a", SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}})
	return &execute.Executor{
		Directory: dir,
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}, dir
}

type preemptFixture struct {
	exec      *execute.Executor
	dir       *directory.Directory
	req       Request
	plan      VictimPlan
	placement model.Placement
	v1, v2    model.Lease
}

func newPreemptFixture(t *testing.T) preemptFixture {
	t.Helper()
	exec, dir := newPreemptExecutor(t)
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	v1 := exec.Bind(model.Pod{ID: "victim-1", Slices: 1, MemoryMiB: 2048}, placement, 10)
	v2 := exec.Bind(model.Pod{ID: "victim-2", Slices: 1, MemoryMiB: 2048}, placement, 20)
	card, _ := dir.Card("card-a")
	req := Request{
		Pod:  model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 4096},
		Card: card,
		Victims: []Victim{
			{LeaseID: v1.ID, PodID: v1.PodID, CardID: "card-a", MemoryMiB: v1.MemoryMiB, Slices: v1.Slices},
			{LeaseID: v2.ID, PodID: v2.PodID, CardID: "card-a", MemoryMiB: v2.MemoryMiB, Slices: v2.Slices},
		},
		Gate: reconcileGate(0),
	}
	plan := Plan(req)
	if !plan.Feasible {
		t.Fatalf("fixture plan not feasible: %+v", plan)
	}
	return preemptFixture{exec: exec, dir: dir, req: req, plan: plan, placement: placement, v1: v1, v2: v2}
}

func reconcileGate(margin int64) reconcile.Gate { return reconcile.Gate{MarginMiB: margin} }

func TestExecutePreemptionSuccess(t *testing.T) {
	tx := newPreemptFixture(t)
	result, err := Execute(tx.exec, tx.req, tx.plan, tx.placement, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Evicted) != 2 || result.LeaseID == "" {
		t.Fatalf("result = %+v", result)
	}
	for _, id := range []string{tx.v1.ID, tx.v2.ID} {
		lease, _ := tx.exec.Leases.Get(id)
		if lease.State != model.LeaseFailed {
			t.Fatalf("victim %s state = %s, want failed", id, lease.State)
		}
	}
	incoming, _ := tx.exec.Leases.Get(result.LeaseID)
	if incoming.State != model.LeaseActive || incoming.PodID != "incoming" {
		t.Fatalf("incoming lease = %+v", incoming)
	}
	card, _ := tx.dir.Card("card-a")
	if card.UsedSlices != 1 || card.DeclaredFreeMiB != 0 || card.MeasuredFreeMiB != 0 {
		t.Fatalf("card after preemption = %+v", card)
	}
}

func TestExecutePreemptionPreflightRejectsInvalid(t *testing.T) {
	tx := newPreemptFixture(t)
	// Infeasible plan fails before any eviction.
	if _, err := Execute(tx.exec, tx.req, VictimPlan{Feasible: false, Reason: "nope"}, tx.placement, 100); !errors.Is(err, ErrNotFeasible) {
		t.Fatalf("infeasible error = %v", err)
	}
	// Duplicate victim.
	dup := tx.plan
	dup.Order = []string{tx.v1.ID, tx.v1.ID}
	if _, err := Execute(tx.exec, tx.req, dup, tx.placement, 100); !errors.Is(err, ErrInvalidVictim) {
		t.Fatalf("duplicate error = %v", err)
	}
	// Wrong card placement.
	badPlacement := tx.placement
	badPlacement.CardID = "card-other"
	if _, err := Execute(tx.exec, tx.req, tx.plan, badPlacement, 100); !errors.Is(err, ErrInvalidPlacement) {
		t.Fatalf("placement error = %v", err)
	}
	// Victim lease already terminal.
	if _, ok := tx.exec.Leases.Claim(tx.v1.ID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, 50); !ok {
		t.Fatal("fixture claim failed")
	}
	if _, err := Execute(tx.exec, tx.req, tx.plan, tx.placement, 100); !errors.Is(err, ErrInvalidVictim) {
		t.Fatalf("terminal victim error = %v", err)
	}
	card, _ := tx.dir.Card("card-a")
	if card.UsedSlices != 2 || card.DeclaredFreeMiB != 0 {
		t.Fatalf("preflight failure mutated card: %+v", card)
	}
}

func TestExecutePreemptionPartialEvictionRollsBack(t *testing.T) {
	tx := newPreemptFixture(t)
	calls := 0
	hooks := ExecutionHooks{
		Evict: func(exec *execute.Executor, leaseID string, nowMillis int64) bool {
			calls++
			if calls == 2 {
				return false
			}
			return exec.Evict(leaseID, "preempt", nowMillis)
		},
	}
	result, err := ExecuteWithHooks(tx.exec, tx.req, tx.plan, tx.placement, 100, hooks)
	var execErr *ExecutionError
	if !errors.As(err, &execErr) {
		t.Fatalf("error = %v, want *ExecutionError", err)
	}
	if execErr.RollbackErr != nil {
		t.Fatalf("rollback error = %v", execErr.RollbackErr)
	}
	if len(result.Evicted) != 1 || execErr.FailedLease != tx.plan.Order[1] {
		t.Fatalf("partial result = %+v error = %+v", result, execErr)
	}
	if strings.Contains(err.Error(), "rollback failed") {
		t.Fatalf("unexpected rollback failure: %v", err)
	}
	assertRestored(t, tx)
}

func TestExecutePreemptionBindFailureRollsBack(t *testing.T) {
	tx := newPreemptFixture(t)
	hooks := ExecutionHooks{
		Bind: func(*execute.Executor, model.Pod, model.Placement, int64) model.Lease {
			return model.Lease{}
		},
	}
	result, err := ExecuteWithHooks(tx.exec, tx.req, tx.plan, tx.placement, 100, hooks)
	var execErr *ExecutionError
	if !errors.As(err, &execErr) || !execErr.BindFailed {
		t.Fatalf("error = %v, want bind failure", err)
	}
	if execErr.RollbackErr != nil {
		t.Fatalf("rollback error = %v", execErr.RollbackErr)
	}
	if len(result.Evicted) != 2 {
		t.Fatalf("evicted = %+v", result.Evicted)
	}
	assertRestored(t, tx)
}

func assertRestored(t *testing.T, tx preemptFixture) {
	t.Helper()
	card, _ := tx.dir.Card("card-a")
	if card.UsedSlices != 2 || card.DeclaredFreeMiB != 0 || card.MeasuredFreeMiB != 0 {
		t.Fatalf("card was not restored: %+v", card)
	}
	for _, id := range []string{tx.v1.ID, tx.v2.ID} {
		lease, _ := tx.exec.Leases.Get(id)
		if lease.State != model.LeaseActive {
			t.Fatalf("victim %s state after rollback = %s, want active", id, lease.State)
		}
	}
	for _, l := range tx.exec.Leases.List() {
		if l.PodID == "incoming" {
			t.Fatal("incoming pod should not have a lease after rollback")
		}
	}
}
