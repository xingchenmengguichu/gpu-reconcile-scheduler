package preempt

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestExecutePreemptionRejectsVictimAccountingMismatch(t *testing.T) {
	tx := newPreemptFixture(t)
	forged := tx.req
	forged.Victims = append([]Victim(nil), tx.req.Victims...)
	forged.Victims[0].MemoryMiB += 1024
	if _, err := Execute(tx.exec, forged, tx.plan, tx.placement, 100); !errors.Is(err, ErrInvalidVictim) {
		t.Fatalf("forged victim accounting err = %v, want ErrInvalidVictim", err)
	}
	assertPreemptUnchanged(t, tx)
}

func TestExecutePreemptionRejectsPlanInsufficientForActualLeases(t *testing.T) {
	tx := newPreemptFixture(t)
	req := tx.req
	req.Victims = []Victim{tx.req.Victims[0]}
	plan := VictimPlan{Order: []string{tx.v1.ID}, Feasible: true}
	if _, err := Execute(tx.exec, req, plan, tx.placement, 100); !errors.Is(err, ErrNotFeasible) {
		t.Fatalf("insufficient actual release err = %v, want ErrNotFeasible", err)
	}
	assertPreemptUnchanged(t, tx)
}

func assertPreemptUnchanged(t *testing.T, tx preemptFixture) {
	t.Helper()
	card, _ := tx.dir.Card("card-a")
	if card.UsedSlices != 2 || card.DeclaredFreeMiB != 0 || card.MeasuredFreeMiB != 0 {
		t.Fatalf("failed preflight mutated card: %+v", card)
	}
	for _, id := range []string{tx.v1.ID, tx.v2.ID} {
		lease, ok := tx.exec.Leases.Get(id)
		if !ok || lease.State != model.LeaseActive {
			t.Fatalf("failed preflight mutated victim %s: %+v, ok=%v", id, lease, ok)
		}
	}
	for _, l := range tx.exec.Leases.List() {
		if l.PodID == "incoming" {
			t.Fatalf("failed preflight created incoming lease: %+v", l)
		}
	}
}
