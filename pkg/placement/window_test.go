package placement

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func windowTestOptions(now int64) WindowOptions {
	return WindowOptions{
		NowMillis: now, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate:    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Checker: feasibility.Checker{},
		Policy: scheduling.Policy{
			Base: scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		},
		Inventory: []model.Card{{
			ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
			SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
			MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_000,
		}},
	}
}

func windowTestRequest(id string, earliest, duration int64) WindowRequest {
	return WindowRequest{
		ID: id, EarliestStartMillis: earliest, DurationMillis: duration,
		Pod: model.Pod{ID: "ns/" + id, Slices: 1, MemoryMiB: 2048, DurationMillis: duration},
	}
}

func TestPlanWindowsHonorsScheduledEndOverDuration(t *testing.T) {
	opts := windowTestOptions(10_600)
	opts.Leases = []model.Lease{{
		ID: "lease-hold", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeasePending, Slices: 4, MemoryMiB: 8192,
		StartMillis: 10_000, ScheduledStartMillis: 11_000, ScheduledEndMillis: 15_000,
		DurationMillis: 4_000,
	}}
	bookings, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 10_600, 1_000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].StartMillis != 15_000 {
		t.Fatalf("start=%d, want scheduled end 15000", bookings[0].StartMillis)
	}
	if bookings[0].ScheduledWaitMillis != 4_400 || bookings[0].RequestedLeadMillis != 0 || bookings[0].WaitMillis != 4_400 {
		t.Fatalf("wait accounting=%+v", bookings[0])
	}
}

func TestPlanWindowsBackfillBaselineComparison(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.Commitments = []WindowCommitment{{
		ID: "locked", CardID: "node-a/card-0", StartMillis: 2_000, EndMillis: 20_000,
		Slices: 4, MemoryMiB: 8192,
	}}
	req := windowTestRequest("short", 1_000, 900)

	fill, errs := PlanWindows([]WindowRequest{req}, opts)
	if len(errs) != 0 || len(fill) != 1 {
		t.Fatalf("backfill bookings=%+v errs=%v", fill, errs)
	}
	if fill[0].StartMillis != 1_000 || fill[0].EndMillis != 1_900 || fill[0].WaitMillis != 0 || fill[0].IdleGapMillis != 900 {
		t.Fatalf("backfill booking=%+v", fill[0])
	}
	baselineOpts := opts
	baselineOpts.DisableBackfill = true
	base, errs := PlanWindows([]WindowRequest{req}, baselineOpts)
	if len(errs) != 0 || len(base) != 1 {
		t.Fatalf("baseline bookings=%+v errs=%v", base, errs)
	}
	if base[0].StartMillis != 20_000 || base[0].WaitMillis != 19_000 || base[0].IdleGapMillis != 0 {
		t.Fatalf("baseline booking=%+v", base[0])
	}
	if base[0].WaitMillis <= fill[0].WaitMillis {
		t.Fatalf("backfill did not reduce wait: baseline=%+v backfill=%+v", base[0], fill[0])
	}
}

func TestPlanWindowsUsesTopologyLinkRanking(t *testing.T) {
	topo, err := topology.New(topology.Spec{
		Endpoints: []topology.Endpoint{
			{ID: "node-a/card-0", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "node-b/card-1", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
			{ID: "node-b/card-2", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
		},
		Links: []topology.Link{{A: "node-b/card-1", B: "node-b/card-2", Class: topology.LinkNVLink}},
	})
	if err != nil {
		t.Fatal(err)
	}
	opts := windowTestOptions(1_000)
	opts.Inventory = []model.Card{
		{
			ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
			SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
			MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_000,
		},
		{
			ID: "node-b/card-1", Node: "node-b", Form: model.FormWhole,
			SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
			MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_000,
		},
		{
			ID: "node-b/card-2", Node: "node-b", Form: model.FormWhole,
			SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
			MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_000,
		},
	}
	opts.Topology = topo
	opts.Peers = []string{"node-b/card-2"}
	opts.LinkWeights = topology.Weights{Bandwidth: 1}
	opts.LinkWeight = 1
	bookings, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 1_000, 1_000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].Placement.CardID != "node-b/card-1" {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	planner := Planner{
		Gate: opts.Gate, Checker: opts.Checker, Policy: opts.Policy,
		Topology: topo, Peers: opts.Peers, LinkWeights: opts.LinkWeights, LinkWeight: opts.LinkWeight,
	}
	plan, err := planner.Decide(1_000, windowTestRequest("r1", 1_000, 1_000).Pod, opts.Inventory, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Placement.CardID != bookings[0].Placement.CardID {
		t.Fatalf("placement=%q reservation=%q", plan.Placement.CardID, bookings[0].Placement.CardID)
	}
}

func TestDecideExactDeviceBlockedByCardLevelLease(t *testing.T) {
	opts := windowTestOptions(1_000)
	devices := []Device{{
		PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0", Healthy: true,
	}}
	leases := []model.Lease{{
		ID: "legacy", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeasePending, Slices: 1, MemoryMiB: 1024,
	}}
	planner := Planner{
		Gate: opts.Gate, Checker: opts.Checker, Policy: opts.Policy,
	}
	plan, err := planner.Decide(1_000, windowTestRequest("r1", 1_000, 1_000).Pod, opts.Inventory, leases, devices)
	if err == nil || plan.Placement.CardID != "" {
		t.Fatalf("plan=%+v err=%v, want rejection while card-level lease is live", plan, err)
	}
	if !containsReason(plan.Rejected, "node-a/card-0", "device_busy") {
		t.Fatalf("rejected reasons=%v", plan.Rejected)
	}
}

func TestPlanWindowsRejectsWithoutWindow(t *testing.T) {
	opts := windowTestOptions(1_000)
	opts.Inventory[0].MeasuredFreeMiB = 1024
	_, errs := PlanWindows([]WindowRequest{windowTestRequest("r1", 1_000, 1_000)}, opts)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), `reservation "r1"`) {
		t.Fatalf("errs=%v", errs)
	}
}

func containsReason(reasons map[string]string, cardID, want string) bool {
	for id, reason := range reasons {
		if id == cardID && reason == want {
			return true
		}
	}
	return false
}
