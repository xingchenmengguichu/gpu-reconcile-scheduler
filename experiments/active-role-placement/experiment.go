package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/roleplacement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

const (
	evidenceClass     = "deterministic_model"
	experimentSeed    = int64(20270101)
	trialsPerScenario = 3

	scenarioPairable        = "paired_placement"
	scenarioRejections      = "placement_rejections"
	scenarioLifecycle       = "group_lifecycle"
	scenarioLifecycleReject = "lifecycle_rejections"

	armDeterministicPair   = "deterministic_pair"
	armNVLinkFilter        = "nvlink_filter"
	armBacktrackingPair    = "backtracking_pair"
	armDistinctCards       = "distinct_cards"
	armConstraintRejects   = "constraint_rejects"
	armLeaseOverlayRejects = "lease_overlay_rejects"
	armDuplicateIdentity   = "duplicate_inventory_identity"
	armCardReuseRejected   = "card_reuse_rejected"
	armDecodeMemberNamed   = "decode_member_named"
	armHoldForOperator     = "hold_for_operator"
	armReleaseAll          = "release_all_on_failure"
	armHalfGroupHeld       = "half_group_held"
	armDuplicateCard       = "duplicate_card"
	armMissingRequestID    = "missing_request_id"
	armEvidenceIncomplete  = "evidence_incomplete"
	armConflictingReplay   = "conflicting_replay"
	armInvalidPolicy       = "invalid_policy"

	regionA   = "region-a"
	tenantA   = "tenant-a"
	logicalAt = int64(1500)
)

type metricRow struct {
	Scenario      string
	Arm           string
	Trial         int
	EvidenceClass string
	Metric        string
	Observed      int64
	Expected      int64
	Pass          bool
}

type checkResult struct {
	Metric   string
	Observed int64
	Expected int64
}

type armRunner struct {
	Name string
	Run  func() ([]checkResult, error)
}

type scenarioRunner struct {
	Name string
	Arms []armRunner
}

var resultHeader = []string{
	"scenario", "arm", "trial", "evidence_class", "metric", "observed", "expected", "pass",
}

func scenarioRunners() []scenarioRunner {
	return []scenarioRunner{
		{Name: scenarioPairable, Arms: []armRunner{
			{Name: armDeterministicPair, Run: runDeterministicPair},
			{Name: armNVLinkFilter, Run: runNVLinkFilter},
			{Name: armBacktrackingPair, Run: runBacktrackingPair},
			{Name: armDistinctCards, Run: runDistinctCards},
		}},
		{Name: scenarioRejections, Arms: []armRunner{
			{Name: armConstraintRejects, Run: runConstraintRejects},
			{Name: armLeaseOverlayRejects, Run: runLeaseOverlayRejects},
			{Name: armDuplicateIdentity, Run: runDuplicateIdentity},
			{Name: armCardReuseRejected, Run: runCardReuseRejected},
			{Name: armDecodeMemberNamed, Run: runDecodeMemberNamed},
		}},
		{Name: scenarioLifecycle, Arms: []armRunner{
			{Name: armHoldForOperator, Run: runHoldForOperator},
			{Name: armReleaseAll, Run: runReleaseAll},
			{Name: armHalfGroupHeld, Run: runHalfGroupHeld},
		}},
		{Name: scenarioLifecycleReject, Arms: []armRunner{
			{Name: armDuplicateCard, Run: runDuplicateCard},
			{Name: armMissingRequestID, Run: runMissingRequestID},
			{Name: armEvidenceIncomplete, Run: runEvidenceIncomplete},
			{Name: armConflictingReplay, Run: runConflictingReplay},
			{Name: armInvalidPolicy, Run: runInvalidPolicy},
		}},
	}
}

func runExperiment() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for _, scenario := range scenarioRunners() {
		for _, arm := range scenario.Arms {
			for trial := 1; trial <= trialsPerScenario; trial++ {
				checks, err := arm.Run()
				if err != nil {
					return nil, fmt.Errorf("%s/%s trial %d: %w", scenario.Name, arm.Name, trial, err)
				}
				for _, check := range checks {
					rows = append(rows, metricRow{
						Scenario: scenario.Name, Arm: arm.Name, Trial: trial,
						EvidenceClass: evidenceClass, Metric: check.Metric,
						Observed: check.Observed, Expected: check.Expected,
						Pass: check.Observed == check.Expected,
					})
				}
			}
		}
	}
	return rows, nil
}

func renderCSV(rows []metricRow) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(resultHeader); err != nil {
		return nil, fmt.Errorf("write CSV header: %w", err)
	}
	for _, row := range rows {
		record := []string{
			row.Scenario, row.Arm, strconv.Itoa(row.Trial), row.EvidenceClass,
			row.Metric, strconv.FormatInt(row.Observed, 10),
			strconv.FormatInt(row.Expected, 10), strconv.FormatBool(row.Pass),
		}
		if err := writer.Write(record); err != nil {
			return nil, fmt.Errorf("write CSV row: %w", err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("flush CSV: %w", err)
	}
	return buffer.Bytes(), nil
}

func renderSummary(rows []metricRow, csvData []byte, repeatMatches bool) []byte {
	failures := failedCheckCount(rows)
	digest := sha256.Sum256(csvData)
	criteria := "pass"
	if failures != 0 || !repeatMatches {
		criteria = "fail"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-role-placement\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClass)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "trials_per_scenario=%d\n", trialsPerScenario)
	fmt.Fprintf(&builder, "scenarios=%d\n", len(scenarioRunners()))
	fmt.Fprintf(&builder, "arms=%d\n", countArms())
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	fmt.Fprintf(&builder, "deterministic_pairs=%d\n", sumMetric(rows, scenarioPairable, armDeterministicPair, "deterministic_pair_assigned"))
	fmt.Fprintf(&builder, "nvlink_pairs=%d\n", sumMetric(rows, scenarioPairable, armNVLinkFilter, "nvlink_pair_assigned"))
	fmt.Fprintf(&builder, "distinct_card_members=%d\n", sumMetric(rows, scenarioPairable, armDistinctCards, "distinct_cards_assigned"))
	fmt.Fprintf(&builder, "hold_released=%d\n", sumMetric(rows, scenarioLifecycle, armHoldForOperator, "compensated_release"))
	fmt.Fprintf(&builder, "auto_released=%d\n", sumMetric(rows, scenarioLifecycle, armReleaseAll, "automatic_release"))
	fmt.Fprintf(&builder, "half_groups_held=%d\n", sumMetric(rows, scenarioLifecycle, armHalfGroupHeld, "capacity_held"))
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "repeat_matches=%t\n", repeatMatches)
	fmt.Fprintf(&builder, "criteria=%s\n", criteria)
	return []byte(builder.String())
}

func failedCheckCount(rows []metricRow) int {
	count := 0
	for _, row := range rows {
		if !row.Pass {
			count++
		}
	}
	return count
}

func countArms() int {
	count := 0
	for _, scenario := range scenarioRunners() {
		count += len(scenario.Arms)
	}
	return count
}

func sumMetric(rows []metricRow, scenario, arm, metric string) int64 {
	var total int64
	for _, row := range rows {
		if row.Scenario == scenario && row.Arm == arm && row.Metric == metric {
			total += row.Observed
		}
	}
	return total
}

func parentDirectory(path string) string {
	return filepath.Dir(path)
}

func check(metric string, observed, expected int64) checkResult {
	return checkResult{Metric: metric, Observed: observed, Expected: expected}
}

func boolValue(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func errorNil(err error) int64 {
	return boolValue(err == nil)
}

func errorIs(err, target error) int64 {
	return boolValue(errors.Is(err, target))
}

func testCard(id, node string, memoryMiB int64) model.Card {
	return model.Card{
		ID: id, Node: node, Form: model.FormWhole, SliceCount: 1, UsedSlices: 0,
		MemoryMiB: memoryMiB, DeclaredFreeMiB: memoryMiB, MeasuredFreeMiB: memoryMiB,
		MeasuredUsedMiB: 0, MeasuredAtMillis: 1000,
	}
}

func timesliceCard(id, node string) model.Card {
	card := testCard(id, node, 4096)
	card.Form = model.FormTimeSlice
	card.SliceCount = 4
	card.MeasuredSliceKnown = true
	card.MeasuredUsedSlices = 0
	return card
}

func testPod(id string, memoryMiB int64) model.Pod {
	return model.Pod{ID: id, Slices: 1, MemoryMiB: memoryMiB, Tenant: tenantA}
}

func testGate() reconcile.Gate {
	return reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000, NowMillis: logicalAt}
}

func testTopology(endpoints []topology.Endpoint, links []topology.Link) (*topology.Topology, error) {
	return topology.New(topology.Spec{Endpoints: endpoints, Links: links})
}

func standardTopology() (*topology.Topology, error) {
	return testTopology([]topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-3", Node: "node-2", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-4", Node: "node-3", Switch: "switch-2", Rack: "rack-2", Domain: "domain-b"},
	}, []topology.Link{
		{A: "card-1", B: "card-2", Class: topology.LinkPCIe},
		{A: "card-1", B: "card-3", Class: topology.LinkNVLink},
	})
}

func standardCards() []model.Card {
	return []model.Card{
		testCard("card-1", "node-1", 4096),
		testCard("card-2", "node-1", 4096),
		testCard("card-3", "node-2", 4096),
		testCard("card-4", "node-3", 4096),
	}
}

func runDeterministicPair() ([]checkResult, error) {
	topo, err := standardTopology()
	if err != nil {
		return nil, err
	}
	plan, err := roleplacement.PlanGroup(roleplacement.Request{
		GroupID:    "group-a",
		Pairs:      []roleplacement.Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}},
		Cards:      standardCards(),
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: topology.DistanceSameSwitch},
	}, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("deterministic_pair_assigned", boolValue(len(plan.Assignments) == 2 &&
			plan.Assignments[0].MemberID == "p1" && plan.Assignments[0].Placement.CardID == "card-1" &&
			plan.Assignments[1].MemberID == "d1" && plan.Assignments[1].Placement.CardID == "card-2"), 1),
		check("same_node_distance", int64(plan.PairDistances[0]), int64(topology.DistanceSameNode)),
		check("pcie_link", boolValue(plan.PairLinks[0] == topology.LinkPCIe), 1),
	}, nil
}

func runNVLinkFilter() ([]checkResult, error) {
	topo, err := standardTopology()
	if err != nil {
		return nil, err
	}
	plan, err := roleplacement.PlanGroup(roleplacement.Request{
		GroupID:  "group-a",
		Pairs:    []roleplacement.Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}},
		Cards:    standardCards(),
		Topology: topo,
		Constraint: roleplacement.Constraint{
			MaxDistance:  topology.DistanceSameSwitch,
			AllowedLinks: []topology.LinkClass{topology.LinkNVLink},
		},
	}, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("nvlink_pair_assigned", boolValue(len(plan.Assignments) == 2 &&
			plan.Assignments[0].Placement.CardID == "card-1" &&
			plan.Assignments[1].Placement.CardID == "card-3"), 1),
		check("nvlink_link", boolValue(plan.PairLinks[0] == topology.LinkNVLink), 1),
		check("same_switch_distance", int64(plan.PairDistances[0]), int64(topology.DistanceSameSwitch)),
	}, nil
}

func runBacktrackingPair() ([]checkResult, error) {
	topo, err := testTopology([]topology.Endpoint{
		{ID: "small-a", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "large-a1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "large-a2", Node: "node-2", Switch: "switch-2", Rack: "rack-1", Domain: "domain-a"},
		{ID: "small-b1", Node: "node-3", Switch: "switch-3", Rack: "rack-2", Domain: "domain-b"},
		{ID: "small-b2", Node: "node-4", Switch: "switch-4", Rack: "rack-2", Domain: "domain-b"},
	}, nil)
	if err != nil {
		return nil, err
	}
	cards := []model.Card{
		testCard("small-a", "node-1", 4096),
		testCard("large-a1", "node-1", 8192),
		testCard("large-a2", "node-2", 8192),
		testCard("small-b1", "node-3", 4096),
		testCard("small-b2", "node-4", 4096),
	}
	plan, err := roleplacement.PlanGroup(roleplacement.Request{
		GroupID: "group-backtrack",
		Pairs: []roleplacement.Pair{
			{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)},
			{Prefill: testPod("p2", 6144), Decode: testPod("d2", 6144)},
		},
		Cards:      cards,
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: topology.DistanceSameDomain},
	}, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	if err != nil {
		return nil, err
	}
	byMember := make(map[string]string, len(plan.Assignments))
	for _, assignment := range plan.Assignments {
		byMember[assignment.MemberID] = assignment.Placement.CardID
	}
	pairTwoLarge := boolValue((byMember["p2"] == "large-a1" && byMember["d2"] == "large-a2") ||
		(byMember["p2"] == "large-a2" && byMember["d2"] == "large-a1"))
	pairOneDomainB := boolValue((byMember["p1"] == "small-b1" && byMember["d1"] == "small-b2") ||
		(byMember["p1"] == "small-b2" && byMember["d1"] == "small-b1"))
	return []checkResult{
		check("pair_two_on_large_cards", pairTwoLarge, 1),
		check("pair_one_on_domain_b", pairOneDomainB, 1),
		check("four_members_assigned", boolValue(len(plan.Assignments) == 4), 1),
	}, nil
}

func runDistinctCards() ([]checkResult, error) {
	topo, err := testTopology([]topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-3", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-4", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	if err != nil {
		return nil, err
	}
	cards := []model.Card{timesliceCard("card-1", "node-1"), timesliceCard("card-2", "node-1"), timesliceCard("card-3", "node-1"), timesliceCard("card-4", "node-1")}
	gate := testGate()
	gate.RequireSliceAccounting = true
	request := roleplacement.Request{
		GroupID: "group-distinct",
		Pairs: []roleplacement.Pair{
			{Prefill: testPod("p1", 512), Decode: testPod("d1", 512)},
			{Prefill: testPod("p2", 512), Decode: testPod("d2", 512)},
		},
		Cards:      cards,
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: 0},
	}
	plan, err := roleplacement.PlanGroup(request, gate, feasibility.Checker{})
	if err != nil {
		return nil, err
	}
	used := make(map[string]struct{}, len(plan.Assignments))
	for _, assignment := range plan.Assignments {
		used[assignment.Placement.CardID] = struct{}{}
	}
	return []checkResult{
		check("distinct_cards_assigned", boolValue(len(plan.Assignments) == 4 && len(used) == 4), 1),
	}, nil
}

func runConstraintRejects() ([]checkResult, error) {
	topo, err := standardTopology()
	if err != nil {
		return nil, err
	}
	request := roleplacement.Request{
		GroupID:    "group-reject",
		Pairs:      []roleplacement.Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}},
		Cards:      []model.Card{testCard("card-1", "node-1", 4096), testCard("card-4", "node-3", 4096)},
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: topology.DistanceSameNode},
	}
	_, err = roleplacement.PlanGroup(request, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	return []checkResult{
		check("unschedulable", errorIs(err, roleplacement.ErrUnschedulable), 1),
		check("card_unchanged", boolValue(request.Cards[0].UsedSlices == 0 && request.Cards[0].MeasuredFreeMiB == 4096), 1),
	}, nil
}

func runLeaseOverlayRejects() ([]checkResult, error) {
	topo, err := standardTopology()
	if err != nil {
		return nil, err
	}
	request := roleplacement.Request{
		GroupID: "group-lease",
		Pairs:   []roleplacement.Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}},
		Cards:   []model.Card{testCard("card-1", "node-1", 4096), testCard("card-2", "node-1", 4096)},
		Leases: []model.Lease{{
			ID: "lease-1", Placement: model.Placement{Node: "node-1", CardID: "card-1"},
			State: model.LeaseActive, MemoryMiB: 4096, Slices: 1,
		}},
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: topology.DistanceSameNode},
	}
	_, err = roleplacement.PlanGroup(request, testGate(), feasibility.Checker{FormPolicy: feasibility.FormPolicyStrict})
	return []checkResult{check("lease_overlay_rejects", errorIs(err, roleplacement.ErrUnschedulable), 1)}, nil
}

func runDuplicateIdentity() ([]checkResult, error) {
	topo, err := standardTopology()
	if err != nil {
		return nil, err
	}
	request := roleplacement.Request{
		GroupID:    "group-duplicate",
		Pairs:      []roleplacement.Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 1024)}},
		Cards:      []model.Card{testCard("card-1", "node-1", 4096), testCard("card-2", "node-1", 4096)},
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: 0},
	}
	request.Cards[0].UUID = "GPU-SHARED"
	request.Cards[1].UUID = "GPU-SHARED"
	_, uuidErr := roleplacement.PlanGroup(request, testGate(), feasibility.Checker{})
	request.Cards[0].UUID = "GPU-1"
	request.Cards[1].UUID = "GPU-2"
	request.Cards[0].PCIAddress = "0000:01:00.0"
	request.Cards[1].PCIAddress = "0000:01:00.0"
	_, pciErr := roleplacement.PlanGroup(request, testGate(), feasibility.Checker{})
	return []checkResult{
		check("duplicate_uuid_rejected", errorIs(uuidErr, roleplacement.ErrInvalidInventory), 1),
		check("duplicate_pci_rejected", errorIs(pciErr, roleplacement.ErrInvalidInventory), 1),
	}, nil
}

func runCardReuseRejected() ([]checkResult, error) {
	topo, err := testTopology([]topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	if err != nil {
		return nil, err
	}
	gate := testGate()
	gate.RequireSliceAccounting = true
	request := roleplacement.Request{
		GroupID: "group-reuse",
		Pairs: []roleplacement.Pair{
			{Prefill: testPod("p1", 512), Decode: testPod("d1", 512)},
			{Prefill: testPod("p2", 512), Decode: testPod("d2", 512)},
		},
		Cards:      []model.Card{timesliceCard("card-1", "node-1"), timesliceCard("card-2", "node-1")},
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: 0},
	}
	_, err = roleplacement.PlanGroup(request, gate, feasibility.Checker{})
	return []checkResult{check("card_reuse_rejected", errorIs(err, roleplacement.ErrUnschedulable), 1)}, nil
}

func runDecodeMemberNamed() ([]checkResult, error) {
	topo, err := testTopology([]topology.Endpoint{
		{ID: "card-1", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
		{ID: "card-2", Node: "node-1", Switch: "switch-1", Rack: "rack-1", Domain: "domain-a"},
	}, nil)
	if err != nil {
		return nil, err
	}
	_, err = roleplacement.PlanGroup(roleplacement.Request{
		GroupID:    "group-decode",
		Pairs:      []roleplacement.Pair{{Prefill: testPod("p1", 1024), Decode: testPod("d1", 4096)}},
		Cards:      []model.Card{testCard("card-1", "node-1", 2048), testCard("card-2", "node-1", 2048)},
		Topology:   topo,
		Constraint: roleplacement.Constraint{MaxDistance: 0},
	}, testGate(), feasibility.Checker{})
	var unschedulable *roleplacement.UnschedulableError
	if !errors.As(err, &unschedulable) {
		return nil, fmt.Errorf("expected UnschedulableError, got %v", err)
	}
	return []checkResult{
		check("decode_role_named", boolValue(unschedulable.Role == roleplacement.RoleDecode), 1),
		check("decode_member_named", boolValue(unschedulable.MemberID == "d1"), 1),
		check("pair_index", int64(unschedulable.PairIndex), 0),
	}, nil
}

func lifecycleMembers() []roleplacement.Member {
	return []roleplacement.Member{
		{ID: "p1", Role: roleplacement.RolePrefill, PairIndex: 0, CardID: "card-1"},
		{ID: "d1", Role: roleplacement.RoleDecode, PairIndex: 0, CardID: "card-2"},
		{ID: "p2", Role: roleplacement.RolePrefill, PairIndex: 1, CardID: "card-3"},
		{ID: "d2", Role: roleplacement.RoleDecode, PairIndex: 1, CardID: "card-4"},
	}
}

func runHoldForOperator() ([]checkResult, error) {
	group, err := roleplacement.NewGroup("group-hold", lifecycleMembers(), roleplacement.FailurePolicyHoldForOperator)
	if err != nil {
		return nil, err
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		return nil, err
	}
	if err := group.Fail("d1", "fail-1", 1100, "preempted"); err != nil {
		return nil, err
	}
	evidence := roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1150}
	for _, memberID := range []string{"p1", "d1", "p2"} {
		if err := group.ObserveRelease(memberID, evidence, 1200); err != nil {
			return nil, err
		}
	}
	checks := []checkResult{
		check("partial_failing", boolValue(group.State() == roleplacement.GroupFailing && !group.CapacityReturned()), 1),
	}
	if err := group.ObserveRelease("d2", evidence, 1200); err != nil {
		return nil, err
	}
	checks = append(checks, check("hold_without_compensate", boolValue(group.State() == roleplacement.GroupFailing && !group.CapacityReturned()), 1))
	if err := group.Compensate("compensate-1", 1300); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("compensated_release", boolValue(group.State() == roleplacement.GroupReleased && group.CapacityReturned()), 1),
		check("compensate_replay", errorNil(group.Compensate("compensate-1", 1400)), 1),
		check("terminal_reactivate_rejected", errorIs(group.Activate("activate-2", 1400), roleplacement.ErrTerminalGroup), 1),
		check("history_ordered", boolValue(len(group.History()) == 3 && group.History()[0].Sequence == 1 && group.History()[2].Operation == "compensate"), 1),
	)
	return checks, nil
}

func runReleaseAll() ([]checkResult, error) {
	group, err := roleplacement.NewGroup("group-release", lifecycleMembers(), roleplacement.FailurePolicyReleaseAllOnFailure)
	if err != nil {
		return nil, err
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		return nil, err
	}
	if err := group.Fail("p1", "fail-1", 1100, "node-lost"); err != nil {
		return nil, err
	}
	evidence := roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1150}
	for _, memberID := range []string{"p1", "d1", "p2"} {
		if err := group.ObserveRelease(memberID, evidence, 1200); err != nil {
			return nil, err
		}
	}
	checks := []checkResult{
		check("partial_evidence_held", boolValue(group.State() == roleplacement.GroupFailing && !group.CapacityReturned()), 1),
	}
	if err := group.ObserveRelease("d2", evidence, 1200); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("automatic_release", boolValue(group.State() == roleplacement.GroupReleased && group.CapacityReturned()), 1),
		check("final_evidence_replay", errorNil(group.ObserveRelease("d2", evidence, 1300)), 1),
		check("release_operation", boolValue(group.History()[len(group.History())-1].Operation == "release"), 1),
		check("terminal_compensate_rejected", errorIs(group.Compensate("compensate-late", 1400), roleplacement.ErrTerminalGroup), 1),
	)
	return checks, nil
}

func runHalfGroupHeld() ([]checkResult, error) {
	group, err := roleplacement.NewGroup("group-half", lifecycleMembers()[:2], roleplacement.FailurePolicyHoldForOperator)
	if err != nil {
		return nil, err
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		return nil, err
	}
	if err := group.Fail("p1", "fail-1", 1100, "lost"); err != nil {
		return nil, err
	}
	evidence := roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1150}
	if err := group.ObserveRelease("p1", evidence, 1200); err != nil {
		return nil, err
	}
	members := group.Members()
	return []checkResult{
		check("capacity_held", boolValue(group.State() == roleplacement.GroupFailing && !group.CapacityReturned()), 1),
		check("failed_member_evidence", boolValue(members[0].State == roleplacement.MemberFailed && members[0].Evidence != nil), 1),
		check("healthy_member_active", boolValue(members[1].State == roleplacement.MemberActive && members[1].Evidence == nil), 1),
	}, nil
}

func runDuplicateCard() ([]checkResult, error) {
	members := lifecycleMembers()
	members[2].CardID = members[0].CardID
	_, err := roleplacement.NewGroup("group-duplicate-card", members, roleplacement.FailurePolicyReleaseAllOnFailure)
	return []checkResult{check("duplicate_card_rejected", errorIs(err, roleplacement.ErrInvalidRequest), 1)}, nil
}

func runMissingRequestID() ([]checkResult, error) {
	group, err := roleplacement.NewGroup("group-request", lifecycleMembers()[:2], roleplacement.FailurePolicyHoldForOperator)
	if err != nil {
		return nil, err
	}
	checks := []checkResult{
		check("activate_without_request_id", errorIs(group.Activate("", 1000), roleplacement.ErrInvalidRequest), 1),
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("fail_without_request_id", errorIs(group.Fail("p1", "", 1100, "lost"), roleplacement.ErrInvalidRequest), 1),
		check("compensate_without_request_id", errorIs(group.Compensate("", 1200), roleplacement.ErrInvalidRequest), 1),
		check("history_unchanged", int64(len(group.History())), 1),
	)
	return checks, nil
}

func runEvidenceIncomplete() ([]checkResult, error) {
	group, err := roleplacement.NewGroup("group-evidence", lifecycleMembers()[:2], roleplacement.FailurePolicyReleaseAllOnFailure)
	if err != nil {
		return nil, err
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		return nil, err
	}
	checks := []checkResult{
		check("evidence_before_failure", errorIs(group.ObserveRelease("p1", roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1050}, 1100), roleplacement.ErrInvalidState), 1),
	}
	if err := group.Fail("p1", "fail-1", 1100, "lost"); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("incomplete_evidence", errorIs(group.ObserveRelease("p1", roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: false, ObservedAtMillis: 1150}, 1200), roleplacement.ErrEvidenceNeeded), 1),
		check("future_evidence", errorIs(group.ObserveRelease("p1", roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1300}, 1200), roleplacement.ErrInvalidRequest), 1),
	)
	return checks, nil
}

func runConflictingReplay() ([]checkResult, error) {
	group, err := roleplacement.NewGroup("group-conflict", lifecycleMembers()[:2], roleplacement.FailurePolicyReleaseAllOnFailure)
	if err != nil {
		return nil, err
	}
	if err := group.Activate("activate-1", 1000); err != nil {
		return nil, err
	}
	if err := group.Fail("p1", "fail-1", 1100, "lost"); err != nil {
		return nil, err
	}
	checks := []checkResult{
		check("fail_replay_conflict", errorIs(group.Fail("p1", "fail-1", 1100, "different"), roleplacement.ErrConflict), 1),
	}
	evidence := roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1150}
	if err := group.ObserveRelease("p1", evidence, 1200); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("evidence_replay", errorNil(group.ObserveRelease("p1", evidence, 1200)), 1),
		check("evidence_conflict", errorIs(group.ObserveRelease("p1", roleplacement.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1160}, 1200), roleplacement.ErrConflict), 1),
	)
	return checks, nil
}

func runInvalidPolicy() ([]checkResult, error) {
	_, err := roleplacement.NewGroup("group-policy", lifecycleMembers()[:2], roleplacement.FailurePolicy("unknown"))
	return []checkResult{check("invalid_policy_rejected", errorIs(err, roleplacement.ErrInvalidRequest), 1)}, nil
}
