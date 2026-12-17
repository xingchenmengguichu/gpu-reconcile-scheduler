package preempt

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func newPriorityFixture(t *testing.T, victimPriority int) (*execute.Executor, *model.Lease, Request, model.Placement) {
	t.Helper()
	exec, dir := newPreemptExecutor(t)
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	victim := exec.Bind(model.Pod{ID: "victim", Slices: 1, MemoryMiB: 4096, Priority: victimPriority}, placement, 10)
	if victim.ID == "" {
		t.Fatal("victim bind failed")
	}
	card, _ := dir.Card("card-a")
	req := Request{
		Pod:  model.Pod{ID: "incoming", Slices: 1, MemoryMiB: 4096, Priority: 5},
		Card: card,
		Victims: []Victim{
			{LeaseID: victim.ID, PodID: victim.PodID, CardID: "card-a", Priority: victimPriority, MemoryMiB: victim.MemoryMiB, Slices: victim.Slices},
		},
		Gate: reconcileGate(0),
	}
	return exec, &victim, req, placement
}

func TestExecuteRejectsForgedPlanWithEqualOrHigherPriorityVictim(t *testing.T) {
	for _, victimPriority := range []int{5, 6} {
		t.Run(map[int]string{5: "equal", 6: "higher"}[victimPriority], func(t *testing.T) {
			exec, victim, req, placement := newPriorityFixture(t, victimPriority)
			if plan := Plan(req); plan.Feasible {
				t.Fatalf("Plan accepted an ineligible victim: %+v", plan)
			}
			forged := VictimPlan{Order: []string{victim.ID}, Feasible: true}
			evictions := 0
			hooks := ExecutionHooks{Evict: func(*execute.Tx, string, int64) bool {
				evictions++
				return true
			}}
			if _, err := ExecuteWithHooks(exec, req, forged, placement, 100, hooks); !errors.Is(err, ErrInvalidVictim) {
				t.Fatalf("forged plan err = %v, want ErrInvalidVictim", err)
			}
			if evictions != 0 {
				t.Fatalf("preflight executed %d eviction(s), want 0", evictions)
			}
			assertPriorityUnchanged(t, exec, victim)
		})
	}
}

func TestExecuteRejectsForgedVictimPriorityMetadata(t *testing.T) {
	exec, victim, req, placement := newPriorityFixture(t, 5)
	req.Pod.Priority = 10
	forged := req
	forged.Victims = []Victim{{
		LeaseID: victim.ID, PodID: victim.PodID, CardID: "card-a",
		Priority: 0, MemoryMiB: victim.MemoryMiB, Slices: victim.Slices,
	}}
	plan := VictimPlan{Order: []string{victim.ID}, Feasible: true}
	if _, err := Execute(exec, forged, plan, placement, 100); !errors.Is(err, ErrInvalidVictim) {
		t.Fatalf("forged victim priority err = %v, want ErrInvalidVictim", err)
	}
	assertPriorityUnchanged(t, exec, victim)
}

func TestExecutePreemptsStrictlyLowerPriorityVictim(t *testing.T) {
	exec, _, req, placement := newPriorityFixture(t, 4)
	plan := Plan(req)
	if !plan.Feasible {
		t.Fatalf("lower priority victim plan = %+v, want feasible", plan)
	}
	result, err := Execute(exec, req, plan, placement, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Evicted) != 1 || result.LeaseID == "" {
		t.Fatalf("result = %+v", result)
	}
}

func TestExecuteExplicitZeroPriorityRejectsEqualVictim(t *testing.T) {
	exec, victim, req, placement := newPriorityFixture(t, 0)
	req.PrioritySet = true
	req.Pod.Priority = 0
	if plan := Plan(req); plan.Feasible {
		t.Fatalf("Plan accepted equal-priority victim for explicit zero preemptor: %+v", plan)
	}
	forged := VictimPlan{Order: []string{victim.ID}, Feasible: true}
	if _, err := Execute(exec, req, forged, placement, 100); !errors.Is(err, ErrInvalidVictim) {
		t.Fatalf("explicit zero priority err = %v, want ErrInvalidVictim", err)
	}
	assertPriorityUnchanged(t, exec, victim)
}

func TestExecuteLegacyUnspecifiedPriorityKeepsPriorityOutOfSelection(t *testing.T) {
	exec, _, req, placement := newPriorityFixture(t, 5)
	req.Pod.Priority = 0
	req.PrioritySet = false
	plan := Plan(req)
	if !plan.Feasible {
		t.Fatalf("legacy unspecified-priority plan = %+v, want feasible", plan)
	}
	result, err := Execute(exec, req, plan, placement, 100)
	if err != nil {
		t.Fatal(err)
	}
	if result.LeaseID == "" {
		t.Fatalf("legacy preemption result = %+v", result)
	}
}

func TestExecuteRejectsInvalidIncomingPodBeforeEviction(t *testing.T) {
	for name, pod := range map[string]model.Pod{
		"empty id":      {ID: "", Slices: 1, MemoryMiB: 4096},
		"negative prio": {ID: "incoming", Slices: 1, MemoryMiB: 4096, Priority: -1},
		"negative dl":   {ID: "incoming", Slices: 1, MemoryMiB: 4096, DeadlineMillis: -1},
	} {
		t.Run(name, func(t *testing.T) {
			exec, victim, req, placement := newPriorityFixture(t, 1)
			req.Pod = pod
			forged := VictimPlan{Order: []string{victim.ID}, Feasible: true}
			evictions := 0
			hooks := ExecutionHooks{Evict: func(*execute.Tx, string, int64) bool {
				evictions++
				return true
			}}
			if _, err := ExecuteWithHooks(exec, req, forged, placement, 100, hooks); !errors.Is(err, ErrNotFeasible) {
				t.Fatalf("invalid pod err = %v, want ErrNotFeasible", err)
			}
			if evictions != 0 {
				t.Fatalf("invalid pod preflight executed %d eviction(s), want 0", evictions)
			}
			assertPriorityUnchanged(t, exec, victim)
		})
	}
}

func assertPriorityUnchanged(t *testing.T, exec *execute.Executor, victim *model.Lease) {
	t.Helper()
	got, ok := exec.Leases.Get(victim.ID)
	if !ok || got.State != model.LeaseActive {
		t.Fatalf("rejected preemption changed victim: %+v ok=%v", got, ok)
	}
	card, _ := exec.Directory.Card("card-a")
	if card.UsedSlices != 1 || card.DeclaredFreeMiB != 0 || card.MeasuredFreeMiB != 0 {
		t.Fatalf("rejected preemption changed card: %+v", card)
	}
	for _, l := range exec.Leases.List() {
		if l.PodID == "incoming" {
			t.Fatalf("rejected preemption created incoming lease: %+v", l)
		}
	}
}
