package gang

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestPlanRejectsNegativePriorityOrDeadline(t *testing.T) {
	cases := []model.Pod{
		{ID: "bad-priority", Slices: 1, MemoryMiB: 1024, Priority: -1},
		{ID: "bad-deadline", Slices: 1, MemoryMiB: 1024, DeadlineMillis: -1},
	}
	for _, pod := range cases {
		_, err := PlanPlacements(Request{
			Pods:  []model.Pod{pod},
			Cards: testCards(),
		}, reconcile.Gate{}, feasibility.Checker{})
		if !errors.Is(err, ErrUnschedulable) {
			t.Fatalf("pod %s: error = %v, want ErrUnschedulable", pod.ID, err)
		}
		var unschedulable *UnschedulableError
		if !errors.As(err, &unschedulable) || unschedulable.Reason != ReasonInvalidRequest {
			t.Fatalf("pod %s: unexpected error: %#v", pod.ID, err)
		}
	}
}

func TestReserveRejectsNegativePriorityOrDeadline(t *testing.T) {
	cases := []model.Pod{
		{ID: "bad-priority", Slices: 1, MemoryMiB: 1024, Priority: -1},
		{ID: "bad-deadline", Slices: 1, MemoryMiB: 1024, DeadlineMillis: -1},
	}
	for _, pod := range cases {
		exec := newExecutor(testCards())
		_, err := Reserve(exec,
			[]model.Placement{{Node: "node-0", CardID: "card-0"}},
			[]model.Pod{pod},
			10,
		)
		if err == nil {
			t.Fatalf("pod %s: Reserve accepted an invalid request", pod.ID)
		}
		if leases := exec.Leases.List(); len(leases) != 0 {
			t.Fatalf("pod %s: failed reserve left leases: %+v", pod.ID, leases)
		}
		card, _ := exec.Directory.Card("card-0")
		if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
			t.Fatalf("pod %s: failed reserve mutated card: %+v", pod.ID, card)
		}
	}
}
