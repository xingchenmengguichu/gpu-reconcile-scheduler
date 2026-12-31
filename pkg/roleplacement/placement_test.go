package roleplacement

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func testCard(id, node string, memoryMiB int64) model.Card {
	return model.Card{
		ID: id, Node: node, Form: model.FormWhole, SliceCount: 1, UsedSlices: 0,
		MemoryMiB: memoryMiB, DeclaredFreeMiB: memoryMiB, MeasuredFreeMiB: memoryMiB,
		MeasuredUsedMiB: 0, MeasuredAtMillis: 1000,
	}
}

func testTopology(t *testing.T, endpoints []topology.Endpoint, links []topology.Link) *topology.Topology {
	t.Helper()
	compiled, err := topology.New(topology.Spec{Endpoints: endpoints, Links: links})
	if err != nil {
		t.Fatalf("topology.New: %v", err)
	}
	return compiled
}

func testGate() reconcile.Gate {
	return reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, NowMillis: 1500}
}

func testPod(id string, memoryMiB int64) model.Pod {
	return model.Pod{ID: id, Slices: 1, MemoryMiB: memoryMiB, Tenant: "tenant-a"}
}

func TestPlanGroupDeterministicPairPlacementAndLinkFilter(t *testing.T) {
	topo := testTopology(t, []topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-3", Node: "node-2", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-4", Node: "node-3", Switch: "switch-2", Rack: "rack-2", Domain: "domain-b"},
	}, []topology.Link{
		{A: "card-1", B: "card-2", Class: topology.LinkPCIe},
		{A: "card-1", B: "card-3", Class: topology.LinkNVLink},
	})
	cards := []model.Card{
		testCard("card-1", "node-1", 4096),
		testCard("card-2", "node-1", 4096),
		testCard("card-3", "node-2", 4096),
		testCard("card-4", "node-3", 4096),
	}
	request := Request{
		GroupID:    "group-a",
		Pairs:      []Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}},
		Cards:      cards,
		Topology:   topo,
		Constraint: Constraint{MaxDistance: topology.DistanceSameSwitch},
	}
	plan, err := PlanGroup(request, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	if err != nil {
		t.Fatalf("PlanGroup: %v", err)
	}
	if plan.GroupID != "group-a" || len(plan.Assignments) != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Assignments[0].MemberID != "p1" || plan.Assignments[0].Role != RolePrefill ||
		plan.Assignments[0].Placement.CardID != "card-1" || plan.Assignments[1].Placement.CardID != "card-2" {
		t.Fatalf("deterministic assignments = %+v", plan.Assignments)
	}
	if plan.PairDistances[0] != topology.DistanceSameNode || plan.PairLinks[0] != topology.LinkPCIe {
		t.Fatalf("pair metrics = %v/%v", plan.PairDistances, plan.PairLinks)
	}

	request.Constraint = Constraint{
		MaxDistance:  topology.DistanceSameSwitch,
		AllowedLinks: []topology.LinkClass{topology.LinkNVLink},
	}
	linkedPlan, err := PlanGroup(request, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	if err != nil {
		t.Fatalf("PlanGroup with NVLink constraint: %v", err)
	}
	if linkedPlan.Assignments[0].Placement.CardID != "card-1" || linkedPlan.Assignments[1].Placement.CardID != "card-3" {
		t.Fatalf("NVLink assignments = %+v", linkedPlan.Assignments)
	}
	if linkedPlan.PairLinks[0] != topology.LinkNVLink || linkedPlan.PairDistances[0] != topology.DistanceSameSwitch {
		t.Fatalf("NVLink pair metrics = %v/%v", linkedPlan.PairDistances, linkedPlan.PairLinks)
	}
}

func TestPlanGroupBacktracksToAllOrNonePlacement(t *testing.T) {
	topo := testTopology(t, []topology.Endpoint{
		{ID: "small-a", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "large-a1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "large-a2", Node: "node-2", Switch: "switch-2", Rack: "rack-1", Domain: "domain-a"},
		{ID: "small-b1", Node: "node-3", Switch: "switch-3", Rack: "rack-2", Domain: "domain-b"},
		{ID: "small-b2", Node: "node-4", Switch: "switch-4", Rack: "rack-2", Domain: "domain-b"},
	}, nil)
	cards := []model.Card{
		testCard("small-a", "node-1", 4096),
		testCard("large-a1", "node-1", 8192),
		testCard("large-a2", "node-2", 8192),
		testCard("small-b1", "node-3", 4096),
		testCard("small-b2", "node-4", 4096),
	}
	request := Request{
		GroupID: "group-backtrack",
		Pairs: []Pair{
			{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)},
			{Prefill: testPod("p2", 6144), Decode: testPod("d2", 6144)},
		},
		Cards:      cards,
		Topology:   topo,
		Constraint: Constraint{MaxDistance: topology.DistanceSameDomain},
	}
	plan, err := PlanGroup(request, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	if err != nil {
		t.Fatalf("PlanGroup: %v", err)
	}
	cardsByMember := make(map[string]string, len(plan.Assignments))
	for _, assignment := range plan.Assignments {
		cardsByMember[assignment.MemberID] = assignment.Placement.CardID
	}
	// The first greedy choice for pair 1 would consume a large card needed by
	// pair 2; backtracking must place pair 2 on the two large cards and pair 1
	// in domain-b.
	if cardsByMember["p2"] == "" || cardsByMember["d2"] == "" {
		t.Fatalf("missing pair 2 assignments: %+v", cardsByMember)
	}
	for _, member := range []string{"p2", "d2"} {
		card := cardsByMember[member]
		if card != "large-a1" && card != "large-a2" {
			t.Fatalf("pair 2 member %s used non-large card %q", member, card)
		}
	}
	for _, member := range []string{"p1", "d1"} {
		card := cardsByMember[member]
		if card != "small-b1" && card != "small-b2" {
			t.Fatalf("pair 1 member %s used %q, want domain-b card", member, card)
		}
	}
}

func TestPlanGroupRejectsPartialAndInvalidRequests(t *testing.T) {
	topo := testTopology(t, []topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	cards := []model.Card{testCard("card-1", "node-1", 4096), testCard("card-2", "node-1", 4096)}
	request := Request{
		GroupID:    "group-fail",
		Pairs:      []Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}, {Prefill: testPod("p2", 1024), Decode: testPod("d2", 1024)}},
		Cards:      cards,
		Topology:   topo,
		Constraint: Constraint{MaxDistance: topology.DistanceSameNode},
	}
	if _, err := PlanGroup(request, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict}); !errors.Is(err, ErrUnschedulable) {
		t.Fatalf("undersized group error = %v, want ErrUnschedulable", err)
	}
	if len(cards) != 2 || cards[0].UsedSlices != 0 || cards[0].MeasuredFreeMiB != 4096 {
		t.Fatalf("failed planning mutated input cards: %+v", cards)
	}

	// An active lease consumes one card, so one pair can no longer be placed.
	request.Pairs = request.Pairs[:1]
	leases := []model.Lease{{
		ID: "lease-1", Placement: model.Placement{Node: "node-1", CardID: "card-1"},
		State: model.LeaseActive, MemoryMiB: 4096, Slices: 1,
	}}
	request.Leases = leases
	if _, err := PlanGroup(request, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict}); err == nil {
		t.Fatal("PlanGroup ignored active lease overlay")
	}
	request.Leases = nil

	invalid := []struct {
		name string
		err  error
	}{
		{"empty group", func() error {
			request.GroupID = ""
			_, err := PlanGroup(request, testGate(), feasibility.Checker{})
			return err
		}()},
		{"missing topology", func() error {
			request.GroupID = "g"
			request.Topology = nil
			_, err := PlanGroup(request, testGate(), feasibility.Checker{})
			return err
		}()},
		{"invalid distance", func() error {
			request.Topology = topo
			request.Constraint.MaxDistance = 5
			_, err := PlanGroup(request, testGate(), feasibility.Checker{})
			return err
		}()},
		{"duplicate member", func() error {
			request.Constraint.MaxDistance = 0
			request.Pairs = []Pair{{Prefill: testPod("same", 1024), Decode: testPod("same", 1024)}}
			_, err := PlanGroup(request, testGate(), feasibility.Checker{})
			return err
		}()},
	}
	for _, testCase := range invalid {
		if testCase.err == nil || !errors.Is(testCase.err, ErrInvalidRequest) {
			t.Fatalf("%s error = %v, want ErrInvalidRequest", testCase.name, testCase.err)
		}
	}
	// Restore a valid lease-free request for the unschedulable negative check.
	request.Leases = nil
}

func TestPlanGroupRejectsDuplicateInventoryAndBadTopology(t *testing.T) {
	topo := testTopology(t, []topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	request := Request{
		GroupID:    "group-invalid",
		Pairs:      []Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}},
		Cards:      []model.Card{testCard("card-1", "node-1", 4096), testCard("card-1", "node-1", 4096)},
		Topology:   topo,
		Constraint: Constraint{MaxDistance: 0},
	}
	if _, err := PlanGroup(request, testGate(), feasibility.Checker{}); !errors.Is(err, ErrInvalidInventory) {
		t.Fatalf("duplicate inventory error = %v", err)
	}
	request.Cards = []model.Card{testCard("missing", "node-1", 4096)}
	if _, err := PlanGroup(request, testGate(), feasibility.Checker{}); !errors.Is(err, ErrInvalidInventory) {
		t.Fatalf("unknown topology card error = %v", err)
	}
	request.Cards = []model.Card{testCard("card-1", "node-other", 4096)}
	if _, err := PlanGroup(request, testGate(), feasibility.Checker{}); !errors.Is(err, ErrInvalidInventory) {
		t.Fatalf("node mismatch error = %v", err)
	}
	request.Cards = []model.Card{
		testCard("card-1", "node-1", 4096),
		testCard("card-2", "node-1", 4096),
	}
	request.Cards[0].UUID = "GPU-SHARED"
	request.Cards[1].UUID = "GPU-SHARED"
	if _, err := PlanGroup(request, testGate(), feasibility.Checker{}); !errors.Is(err, ErrInvalidInventory) {
		t.Fatalf("duplicate uuid inventory error = %v", err)
	}
	request.Cards[0].UUID = "GPU-1"
	request.Cards[1].UUID = "GPU-2"
	request.Cards[0].PCIAddress = "0000:01:00.0"
	request.Cards[1].PCIAddress = "0000:01:00.0"
	if _, err := PlanGroup(request, testGate(), feasibility.Checker{}); !errors.Is(err, ErrInvalidInventory) {
		t.Fatalf("duplicate pci inventory error = %v", err)
	}
}

func TestPlanGroupUsesEachCardAtMostOnce(t *testing.T) {
	topo := testTopology(t, []topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	timesliceCard := func(id string) model.Card {
		card := testCard(id, "node-1", 4096)
		card.Form = model.FormTimeSlice
		card.SliceCount = 4
		card.MeasuredSliceKnown = true
		card.MeasuredUsedSlices = 0
		return card
	}
	gate := testGate()
	gate.RequireSliceAccounting = true
	request := Request{
		GroupID: "group-cards-once",
		Pairs: []Pair{
			{Prefill: testPod("p1", 512), Decode: testPod("d1", 512)},
			{Prefill: testPod("p2", 512), Decode: testPod("d2", 512)},
		},
		Cards:      []model.Card{timesliceCard("card-1"), timesliceCard("card-2")},
		Topology:   topo,
		Constraint: Constraint{MaxDistance: 0},
	}
	if _, err := PlanGroup(request, gate, feasibility.Checker{}); !errors.Is(err, ErrUnschedulable) {
		t.Fatalf("card reuse error = %v, want ErrUnschedulable", err)
	}
	request.Cards = append(request.Cards, timesliceCard("card-3"), timesliceCard("card-4"))
	request.Topology = testTopology(t, []topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-3", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-4", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	plan, err := PlanGroup(request, gate, feasibility.Checker{})
	if err != nil {
		t.Fatalf("PlanGroup with distinct cards: %v", err)
	}
	used := make(map[string]string)
	for _, assignment := range plan.Assignments {
		if previous, duplicate := used[assignment.Placement.CardID]; duplicate {
			t.Fatalf("members %s and %s share card %s", previous, assignment.MemberID, assignment.Placement.CardID)
		}
		used[assignment.Placement.CardID] = assignment.MemberID
	}
}

func TestPlanGroupNamesDecodeMemberWhenNoDecodeCardFits(t *testing.T) {
	topo := testTopology(t, []topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	request := Request{
		GroupID: "group-decode-fail",
		Pairs: []Pair{{
			Prefill: testPod("p1", 1024),
			Decode:  testPod("d1", 4096),
		}},
		Cards:      []model.Card{testCard("card-1", "node-1", 2048), testCard("card-2", "node-1", 2048)},
		Topology:   topo,
		Constraint: Constraint{MaxDistance: 0},
	}
	_, err := PlanGroup(request, testGate(), feasibility.Checker{})
	var unschedulable *UnschedulableError
	if !errors.As(err, &unschedulable) {
		t.Fatalf("error = %v, want UnschedulableError", err)
	}
	if unschedulable.PairIndex != 0 || unschedulable.Role != RoleDecode || unschedulable.MemberID != "d1" || unschedulable.Reason == "" {
		t.Fatalf("unschedulable detail = %+v", unschedulable)
	}
}
