package placement

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestPlanWindowsDoesNotFreeActiveLeaseAtScheduledEnd(t *testing.T) {
	opts := windowTestOptions(1000)
	opts.Leases = []model.Lease{{
		ID: "active", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeaseActive, StartMillis: 1000, ActivationMillis: 1000,
		ScheduledStartMillis: 1000, ScheduledEndMillis: 5000,
		Slices: 4, MemoryMiB: 8192,
	}}
	if bookings, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 1000, 1000)}, opts); len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], ErrNoWindow) {
		t.Fatalf("active lease was projected free: bookings=%+v errs=%v", bookings, errs)
	}
	opts.Leases[0].HardEndMillis = 5000
	bookings, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 1000, 1000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis != 5000 {
		t.Fatalf("bounded active lease = %+v errs=%v, want start 5000", bookings, errs)
	}
}

func TestPlanWindowsIncludesHoldWindowInCommitments(t *testing.T) {
	opts := windowTestOptions(1000)
	high := windowTestRequest("high", 5000, 1000)
	high.Pod.Priority = 10
	high.Pod.Slices = 4
	high.Pod.MemoryMiB = 8192
	low := windowTestRequest("low", 1000, 4000)
	low.Pod.Slices = 4
	low.Pod.MemoryMiB = 8192
	bookings, errs := PlanWindows([]WindowRequest{low, high}, opts)
	if len(errs) != 0 || len(bookings) != 2 {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].RequestID != "high" || bookings[0].HoldStartMillis != 4500 {
		t.Fatalf("high booking=%+v", bookings[0])
	}
	if bookings[1].StartMillis != 6000 {
		t.Fatalf("low booking overlapped hold window: %+v", bookings[1])
	}
}

func TestImmediateAndWindowMarginDecisionMatches(t *testing.T) {
	card := model.Card{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 1500, MeasuredFreeMiB: 4000,
		MeasuredAtMillis: 1000,
	}
	pod := model.Pod{ID: "ns/r1", Slices: 1, MemoryMiB: 1400, DurationMillis: 1000}
	gate := reconcile.Gate{MarginMiB: 200, MaxAgeMillis: 10_000, NowMillis: 1000}
	checker := feasibility.Checker{}
	policy := scheduling.Policy{Base: scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}}}
	planner := Planner{Gate: gate, Checker: checker, Policy: policy}
	plan, err := planner.Decide(1000, pod, []model.Card{card}, nil, nil)
	if err != nil {
		t.Fatalf("immediate Decide rejected margin-consistent card: %v", err)
	}
	bookings, errs := PlanWindows([]WindowRequest{{
		ID: "r1", Pod: pod, EarliestStartMillis: 1000, DurationMillis: 1000,
	}}, WindowOptions{
		NowMillis: 1000, HoldBeforeMillis: 500, SearchHorizonMillis: 10_000,
		Gate: gate, Checker: checker, Policy: policy, Inventory: []model.Card{card},
	})
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis != 1000 || plan.Placement.CardID != "node-a/card-0" {
		t.Fatalf("immediate/window disagreement: plan=%+v bookings=%+v errs=%v", plan, bookings, errs)
	}
}
