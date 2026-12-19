package reservation

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func testCards() []model.Card {
	return []model.Card{
		{
			ID: "card-a", Node: "node-a", Form: model.FormWhole,
			SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
			MeasuredFreeMiB: 4096, MeasuredAtMillis: 1_000,
		},
		{
			ID: "card-b", Node: "node-a", Form: model.FormWhole,
			SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
			MeasuredFreeMiB: 4096, MeasuredAtMillis: 1_000,
		},
	}
}

func baseOptions(now int64) Options {
	return Options{
		NowMillis: now, HoldBeforeMillis: 500, SearchHorizonMillis: 100_000,
		Gate:      reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Checker:   feasibility.Checker{},
		Scorer:    scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		Inventory: testCards(),
	}
}

func testRequest(id string, earliest int64, duration int64) Request {
	return Request{
		ID: id, EarliestStartMillis: earliest, DurationMillis: duration,
		Pod: model.Pod{ID: "ns/" + id, Slices: 1, MemoryMiB: 4096, DurationMillis: duration},
	}
}

func TestPlanImmediateAndHoldWindow(t *testing.T) {
	opts := baseOptions(1_000)
	bookings, errs := Plan([]Request{testRequest("r1", 1_000, 5_000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	b := bookings[0]
	if b.StartMillis != 1_000 || b.EndMillis != 6_000 || b.WaitMillis != 0 || b.HoldStartMillis != 1_000 {
		t.Fatalf("booking = %+v", b)
	}
	if b.Placement.CardID != "card-a" {
		t.Fatalf("tie-break card = %q, want card-a", b.Placement.CardID)
	}
	// A future start holds only in the configured pre-start window. The
	// requested lead time is separate from scheduling wait.
	future := baseOptions(1_000)
	req := testRequest("r2", 10_000, 2_000)
	bookings, errs = Plan([]Request{req}, future)
	if len(errs) != 0 || bookings[0].StartMillis != 10_000 || bookings[0].HoldStartMillis != 9_500 ||
		bookings[0].RequestedLeadMillis != 9_000 || bookings[0].ScheduledWaitMillis != 0 || bookings[0].WaitMillis != 0 {
		t.Fatalf("future booking = %+v errs=%v", bookings, errs)
	}
}

func TestPlanWaitsForLeaseReleaseWithKnownDuration(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	opts.Leases = []model.Lease{{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 500, ActivationMillis: 500, DurationMillis: 10_000,
		HardEndMillis: 10_500, Slices: 1, MemoryMiB: 4096,
	}}
	bookings, errs := Plan([]Request{testRequest("r1", 1_000, 2_000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].StartMillis != 10_500 || bookings[0].WaitMillis != 9_500 {
		t.Fatalf("booking = %+v, want start 10500", bookings[0])
	}
}

func TestPlanBackfillsBeforeFutureCommitment(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	opts.Commitments = []Commitment{{
		ID: "locked", CardID: "card-a", StartMillis: 2_000, EndMillis: 20_000,
		Slices: 1, MemoryMiB: 4096,
	}}
	// A 5s request cannot fit before the 2s commitment; it waits for the end.
	bookings, errs := Plan([]Request{testRequest("long", 1_000, 5_000)}, opts)
	if len(errs) != 0 || bookings[0].StartMillis != 20_000 {
		t.Fatalf("long booking=%+v errs=%v", bookings, errs)
	}
	// A short request fits in the idle gap before the locked window.
	bookings, errs = Plan([]Request{testRequest("short", 1_000, 900)}, opts)
	if len(errs) != 0 || bookings[0].StartMillis != 1_000 || bookings[0].EndMillis != 1_900 {
		t.Fatalf("short booking=%+v errs=%v", bookings, errs)
	}
}

func TestPlanQueueOrderAndNoOverlap(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Inventory = opts.Inventory[:1]
	high := testRequest("high", 1_000, 5_000)
	high.Pod.Priority = 10
	low := testRequest("low", 1_000, 5_000)
	bookings, errs := Plan([]Request{low, high}, opts)
	if len(errs) != 0 || len(bookings) != 2 {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].RequestID != "high" || bookings[1].RequestID != "low" {
		t.Fatalf("order = %q,%q, want high,low", bookings[0].RequestID, bookings[1].RequestID)
	}
	if bookings[0].StartMillis != 1_000 || bookings[1].StartMillis != 6_000 {
		t.Fatalf("overlap or wrong starts: %+v", bookings)
	}
}

func TestPlanExactDeviceAndPartitionSelection(t *testing.T) {
	opts := baseOptions(1_000)
	opts.Devices = []placement.Device{
		{PoolID: "node-a", DeviceID: "gpu-0", PartitionID: "part-0", CardID: "card-a", Healthy: true},
		{PoolID: "node-a", DeviceID: "gpu-1", PartitionID: "part-0", CardID: "card-b", Healthy: true},
	}
	opts.Leases = []model.Lease{{
		ID: "lease-a", Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State: model.LeaseActive, StartMillis: 1_000, DurationMillis: 20_000, HardEndMillis: 21_000,
		DeviceID: "node-a/gpu-0", PartitionID: "part-0", Slices: 1, MemoryMiB: 4096,
	}}
	bookings, errs := Plan([]Request{testRequest("r1", 1_000, 2_000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].Placement.CardID != "card-b" || bookings[0].DeviceID != "gpu-1" || bookings[0].PartitionID != "part-0" {
		t.Fatalf("device booking = %+v", bookings[0])
	}
	// Exact card-a is busy for its duration; if it is the only device, no slot
	// exists before the lease ends.
	opts.Inventory = opts.Inventory[:1]
	opts.Devices = opts.Devices[:1]
	bookings, errs = Plan([]Request{testRequest("r2", 1_000, 2_000)}, opts)
	if len(errs) != 0 || len(bookings) != 1 || bookings[0].StartMillis != 21_000 {
		t.Fatalf("device wait bookings=%+v errs=%v", bookings, errs)
	}
}

func TestPlanTopologyConstraintAndValidation(t *testing.T) {
	topo, err := topology.New(topology.Spec{Endpoints: []topology.Endpoint{
		{ID: "card-a", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
		{ID: "card-b", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	opts := baseOptions(1_000)
	opts.Topology = topo
	opts.Inventory[1].Node = "node-b"
	req := testRequest("r1", 1_000, 1_000)
	req.TopologyConstraint = topology.Constraint{Switch: "sw-b"}
	bookings, errs := Plan([]Request{req}, opts)
	if len(errs) != 0 || bookings[0].Placement.CardID != "card-b" {
		t.Fatalf("topology booking=%+v errs=%v", bookings, errs)
	}
	bad := testRequest("bad", 1_000, 0)
	if _, errs := Plan([]Request{bad}, opts); len(errs) == 0 || !strings.Contains(errs[0].Error(), "duration") {
		t.Fatalf("zero duration errs=%v", errs)
	}
	// A deadline before the earliest feasible completion rejects the request.
	late := testRequest("late", 1_000, 5_000)
	late.Pod.DeadlineMillis = 2_000
	if _, errs := Plan([]Request{late}, opts); len(errs) == 0 {
		t.Fatal("deadline-miss request was planned")
	}
}
