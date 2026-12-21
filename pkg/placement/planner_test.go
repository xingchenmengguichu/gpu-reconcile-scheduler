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

func testCards() []model.Card {
	return []model.Card{
		{
			ID: "node-a/card-0", Node: "node-a", Form: model.FormTimeSlice,
			SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
			MeasuredFreeMiB: 7168, MeasuredUsedMiB: 1024, MeasuredAtMillis: 1_000,
		},
		{
			ID: "node-a/card-1", Node: "node-a", Form: model.FormTimeSlice,
			SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
			MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096, MeasuredAtMillis: 1_000,
		},
	}
}

func basePlanner() Planner {
	return Planner{
		Gate:    reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 10_000},
		Checker: feasibility.Checker{},
		Policy: scheduling.Policy{
			Base: scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		},
	}
}

func TestDecidePicksFeasibleHighestScoreAndOverlaysLeases(t *testing.T) {
	planner := basePlanner()
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 2048}
	plan, err := planner.Decide(1_000, pod, testCards(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Placement.CardID == "" || plan.Placement.Node != "node-a" {
		t.Fatalf("plan = %+v", plan)
	}
	// A live lease on the first card must be accounted for before deciding.
	leases := []model.Lease{{
		ID: "lease-1", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeasePending, StartMillis: 900, Slices: 4, MemoryMiB: 8192,
	}}
	plan, err = planner.Decide(1_000, pod, testCards(), leases, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Placement.CardID != "node-a/card-1" {
		t.Fatalf("lease overlay did not avoid card-0: %+v", plan)
	}
}

func TestDecideRejectsGateAndStaleCards(t *testing.T) {
	planner := basePlanner()
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 4096}
	// card-0 measured free 7168 fits; make it stale and shrink measured free on
	// card-1 so the gate rejects both before scoring.
	cards := testCards()
	cards[0].Stale = true
	cards[1].MeasuredFreeMiB = 1024
	if _, err := planner.Decide(1_000, pod, cards, nil, nil); err == nil || !strings.Contains(err.Error(), "no feasible card") {
		t.Fatalf("error = %v, want no feasible card", err)
	}
}

func TestDecideTopologyConstraintAndLinkRank(t *testing.T) {
	spec := topology.Spec{
		Endpoints: []topology.Endpoint{
			{ID: "node-a/card-0", Node: "node-a", Switch: "sw-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "node-b/card-1", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
			{ID: "node-b/card-2", Node: "node-b", Switch: "sw-b", Rack: "rack-a", Domain: "domain-a"},
		},
		Links: []topology.Link{
			{A: "node-b/card-1", B: "node-b/card-2", Class: topology.LinkNVLink},
		},
	}
	topo, err := topology.New(spec)
	if err != nil {
		t.Fatal(err)
	}
	cards := testCards()
	cards[1].ID = "node-b/card-1"
	cards[1].Node = "node-b"
	cards = append(cards, model.Card{
		ID: "node-b/card-2", Node: "node-b", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 7168, MeasuredUsedMiB: 1024, MeasuredAtMillis: 1_000,
	})
	planner := basePlanner()
	planner.Topology = topo
	planner.Constraint = topology.Constraint{Switch: "sw-b"}
	planner.Peers = []string{"node-b/card-2"}
	planner.LinkWeights = topology.Weights{Bandwidth: 1}
	planner.LinkWeight = 1
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 2048}
	plan, err := planner.Decide(1_000, pod, cards, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Placement.CardID != "node-b/card-1" && plan.Placement.CardID != "node-b/card-2" {
		t.Fatalf("constraint not applied: %+v", plan)
	}
	if plan.TopologyScore == 0 {
		t.Fatalf("link rank not applied: %+v", plan)
	}
	if plan.Placement.CardID != "node-b/card-1" {
		t.Fatalf("expected NVLink peer card-1 to win near-tie: %+v", plan)
	}
	planner.Constraint = topology.Constraint{Switch: "sw-missing"}
	if _, err := planner.Decide(1_000, pod, cards, nil, nil); err == nil || !strings.Contains(err.Error(), "topology constraint") {
		t.Fatalf("missing constraint error = %v", err)
	}
	planner.Constraint = topology.Constraint{}
	planner.Peers = nil
	// A card absent from the topology fails closed while topology is active.
	incomplete := append([]model.Card(nil), cards...)
	incomplete = append(incomplete, model.Card{ID: "node-a/card-9", Node: "node-a", SliceCount: 1, MemoryMiB: 1024})
	if _, err := planner.Decide(1_000, pod, incomplete, nil, nil); err == nil || !strings.Contains(err.Error(), "missing card") {
		t.Fatalf("incomplete topology error = %v", err)
	}
}

func TestDecideExactDeviceAvailability(t *testing.T) {
	planner := basePlanner()
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 2048}
	devices := []Device{
		{PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0", Healthy: true},
		{PoolID: "node-a", DeviceID: "gpu-1", CardID: "node-a/card-1", Healthy: true, ReadyAtMillis: 2_000},
	}
	plan, err := planner.Decide(1_000, pod, testCards(), nil, devices)
	if err != nil {
		t.Fatal(err)
	}
	if plan.DeviceID != "gpu-0" || plan.PoolID != "node-a" || plan.Placement.CardID != "node-a/card-0" {
		t.Fatalf("device plan = %+v", plan)
	}
	// Exact device in use by a lease must be skipped; if only the unavailable
	// device remains, fail closed.
	leases := []model.Lease{{
		ID: "lease-device", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeaseActive, DeviceID: "node-a/gpu-0", Slices: 1, MemoryMiB: 1024,
	}}
	if _, err := planner.Decide(1_000, pod, testCards(), leases, devices); err == nil {
		t.Fatal("device-in-use plan succeeded")
	}
	// Partition identity is also checked.
	partitionDevices := []Device{
		{PoolID: "node-a", DeviceID: "gpu-0-part-0", PartitionID: "part-0", CardID: "node-a/card-0", Healthy: true},
		{PoolID: "node-a", DeviceID: "gpu-1-part-0", PartitionID: "part-0", CardID: "node-a/card-1", Healthy: true},
	}
	partLeases := []model.Lease{{
		ID: "lease-part", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeaseActive, DeviceID: "node-a/gpu-x", PartitionID: "part-0", Slices: 1, MemoryMiB: 1024,
	}}
	plan, err = planner.Decide(1_000, pod, testCards(), partLeases, partitionDevices)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Placement.CardID != "node-a/card-1" || plan.PartitionID != "part-0" {
		t.Fatalf("partition plan = %+v", plan)
	}
}

func TestPlannerValidate(t *testing.T) {
	planner := basePlanner()
	if err := planner.Validate(); err != nil {
		t.Fatal(err)
	}
	planner.LinkWeight = 1
	if err := planner.Validate(); err == nil {
		t.Fatal("link weight without topology accepted")
	}
	planner.LinkWeight = -1
	if err := planner.Validate(); err == nil {
		t.Fatal("negative link weight accepted")
	}
}
