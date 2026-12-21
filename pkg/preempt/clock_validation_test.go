package preempt

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestPlanRejectsNegativeGateMaxAge(t *testing.T) {
	plan := Plan(Request{
		Pod:  model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Card: testCard(4096, 4, 0),
		Gate: reconcile.Gate{MarginMiB: 0, MaxAgeMillis: -1},
	})
	if plan.Feasible || plan.Reason != ReasonInvalidRequest {
		t.Fatalf("plan = %+v, want infeasible %q", plan, ReasonInvalidRequest)
	}
}
