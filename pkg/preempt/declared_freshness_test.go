package preempt

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func declaredFreshnessTestRequest(declaredAt int64) Request {
	return Request{
		Pod: model.Pod{ID: "pod-declared", Slices: 1, MemoryMiB: 1024},
		Card: model.Card{
			ID: "card-a", Node: "node-a", SliceCount: 4,
			MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
			MeasuredAtMillis: 1900, DeclaredSampledAtMillis: declaredAt,
		},
		Gate: reconcile.Gate{
			MarginMiB: 0, MaxAgeMillis: 1000,
			DeclaredMaxAgeMillis: 1000, NowMillis: 2000,
		},
	}
}

func TestPlanDeclaredFreshnessFastPath(t *testing.T) {
	if plan := Plan(declaredFreshnessTestRequest(1900)); !plan.Feasible || len(plan.Order) != 0 {
		t.Fatalf("fresh declared plan = %+v, want empty feasible plan", plan)
	}
	for _, tc := range []struct {
		name       string
		declaredAt int64
	}{
		{name: "missing declared timestamp", declaredAt: 0},
		{name: "old declared timestamp", declaredAt: 500},
		{name: "future declared timestamp", declaredAt: 2100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := Plan(declaredFreshnessTestRequest(tc.declaredAt))
			if plan.Feasible || plan.Reason != ReasonDeclaredStale {
				t.Fatalf("plan = %+v, want infeasible ReasonDeclaredStale", plan)
			}
		})
	}
	req := declaredFreshnessTestRequest(1900)
	req.Gate.DeclaredMaxAgeMillis = -1
	if plan := Plan(req); plan.Feasible || plan.Reason != ReasonInvalidRequest {
		t.Fatalf("negative declared max age plan = %+v, want ReasonInvalidRequest", plan)
	}
}
