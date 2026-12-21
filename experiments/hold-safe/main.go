// Command hold-safe runs the pre-registered hold-interval reservation planning
// experiment. It compares legacy planning, opt-in hold-safe planning, and a
// deterministic replan carry cycle on fixed synthetic inputs. It writes one
// deterministic summary CSV and does not run upstream schedulers or touch a
// cluster.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"hash/fnv"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

const (
	nowMillis          = int64(1_100_000)
	horizonMillis      = int64(1_800_000)
	gateMarginMiB      = int64(256)
	maxSampleAgeMillis = int64(10_000)
	requestsPerSeed    = 12
	defaultOutputPath  = "experiments/hold-safe/data/hold-safe.csv"
)

var (
	leadChoicesMillis      = []int64{0, 90_000, 210_000, 330_000, 600_000}
	memoryChoicesMiB       = []int64{2_048, 4_096, 6_144}
	seeds                  = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	holdBeforeLevelsMillis = []int64{60_000, 300_000, 600_000}
	durationLevelsMillis   = []int64{60_000, 300_000, 600_000}
	loadLevels             = []int{4, 8, 12}
	backfillArms           = []backfillArm{{name: "on", disable: false}, {name: "off", disable: true}}
	arms                   = []armSpec{
		{name: "current", holdSafe: false, replan: false, carry: false},
		{name: "hold_safe", holdSafe: true, replan: false, carry: false},
		{name: "current_replan_carry", holdSafe: false, replan: true, carry: true},
		{name: "hold_safe_replan_carry", holdSafe: true, replan: true, carry: true},
		{name: "current_replan_nocarry", holdSafe: false, replan: true, carry: false},
	}
)

type backfillArm struct {
	name    string
	disable bool
}

type armSpec struct {
	name     string
	holdSafe bool
	replan   bool
	carry    bool
}

type scenario struct {
	cards       []model.Card
	devices     []placement.Device
	leases      []model.Lease
	commitments []reservation.Commitment
	topology    *topology.Topology
}

func main() {
	outPath := flag.String("out", defaultOutputPath, "summary CSV output")
	flag.Parse()

	fixed, err := buildScenario()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	runs := runGrid(fixed)
	cells := summarizeGrid(runs)
	if err := writeCellCSV(*outPath, cells); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d summary rows from %d runs to %s\n", len(cells), len(runs), *outPath)
}

func buildScenario() (scenario, error) {
	cardIDs := []string{"zone-a/card-0", "zone-a/card-1", "zone-b/card-0", "zone-b/card-1"}
	nodes := []string{"zone-a", "zone-a", "zone-b", "zone-b"}
	cards := make([]model.Card, 0, len(cardIDs))
	for index, cardID := range cardIDs {
		cards = append(cards, freshCard(cardID, nodes[index]))
	}
	devices := []placement.Device{
		{PoolID: "zone-a", DeviceID: "gpu-a0", CardID: "zone-a/card-0", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
		{PoolID: "zone-a", DeviceID: "gpu-a1", CardID: "zone-a/card-1", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
		{PoolID: "zone-b", DeviceID: "gpu-b0", CardID: "zone-b/card-0", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
		{PoolID: "zone-b", DeviceID: "gpu-b1", CardID: "zone-b/card-1", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
	}
	leases := []model.Lease{
		{
			ID: "lease-active-unbounded", PodID: "ns/old-unbounded", PodUID: "uid-old-unbounded",
			Placement:   model.Placement{Node: "zone-a", CardID: "zone-a/card-0"},
			State:       model.LeaseActive,
			StartMillis: nowMillis - 70_000, ActivationMillis: nowMillis - 70_000,
			ScheduledStartMillis: nowMillis - 70_000, ScheduledEndMillis: nowMillis + 840_000,
			DurationMillis: 910_000, DeviceID: "zone-a/gpu-a0", Source: "dra",
			ClaimID: "default/claim-unbounded", AllocationID: "alloc-unbounded", ClaimUID: "uid-claim-unbounded",
			Slices: 4, MemoryMiB: 8_192, LastActiveMillis: nowMillis - 70_000,
		},
		{
			ID: "lease-pending-held", PodID: "ns/held", PodUID: "uid-held",
			Placement:            model.Placement{Node: "zone-a", CardID: "zone-a/card-1"},
			State:                model.LeasePending,
			StartMillis:          nowMillis - 15_000,
			ScheduledStartMillis: nowMillis + 150_000, ScheduledEndMillis: nowMillis + 570_000,
			DurationMillis: 420_000, DeviceID: "zone-a/gpu-a1", Source: "reservation",
			ClaimID: "default/claim-held", AllocationID: "alloc-held", ClaimUID: "uid-claim-held",
			Slices: 2, MemoryMiB: 4_096, LastActiveMillis: nowMillis - 15_000,
		},
		{
			ID: "lease-active-bounded", PodID: "ns/old-bounded", PodUID: "uid-old-bounded",
			Placement:   model.Placement{Node: "zone-b", CardID: "zone-b/card-1"},
			State:       model.LeaseActive,
			StartMillis: nowMillis - 120_000, ActivationMillis: nowMillis - 120_000,
			ScheduledStartMillis: nowMillis - 120_000, ScheduledEndMillis: nowMillis + 180_000,
			HardEndMillis: nowMillis + 210_000, DurationMillis: 300_000,
			DeviceID: "zone-b/gpu-b1", Source: "dra",
			ClaimID: "default/claim-bounded", AllocationID: "alloc-bounded", ClaimUID: "uid-claim-bounded",
			Slices: 2, MemoryMiB: 4_096, LastActiveMillis: nowMillis - 120_000,
		},
	}
	commitments := []reservation.Commitment{{
		ID: "locked-gap", CardID: "zone-b/card-0", DeviceID: "zone-b/gpu-b0",
		StartMillis: nowMillis + 120_000, EndMillis: nowMillis + 420_000,
		Slices: 2, MemoryMiB: 4_096,
	}}
	compiledTopology, err := topology.New(topology.Spec{
		Endpoints: []topology.Endpoint{
			{ID: "zone-a/card-0", Node: "zone-a", Switch: "switch-zone-a", Rack: "rack-zone-a", Domain: "domain-zone"},
			{ID: "zone-a/card-1", Node: "zone-a", Switch: "switch-zone-a", Rack: "rack-zone-a", Domain: "domain-zone"},
			{ID: "zone-b/card-0", Node: "zone-b", Switch: "switch-zone-b", Rack: "rack-zone-b", Domain: "domain-zone"},
			{ID: "zone-b/card-1", Node: "zone-b", Switch: "switch-zone-b", Rack: "rack-zone-b", Domain: "domain-zone"},
		},
	})
	if err != nil {
		return scenario{}, fmt.Errorf("hold-safe: build topology: %w", err)
	}
	return scenario{cards: cards, devices: devices, leases: leases, commitments: commitments, topology: compiledTopology}, nil
}

func freshCard(id, node string) model.Card {
	return model.Card{
		ID: id, Node: node, Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8_192,
		DeclaredFreeMiB: 8_192, MeasuredFreeMiB: 8_192, MeasuredUsedMiB: 0,
		UsedSlices: 0, MeasuredAtMillis: nowMillis,
	}
}

func seedFor(seed int64) int64 {
	hash := fnv.New64a()
	_, _ = fmt.Fprintf(hash, "hold-safe/%d", seed)
	return int64(hash.Sum64())
}

func buildRequests(seed int64, durationMillis int64) []reservation.Request {
	generator := rand.New(rand.NewSource(seedFor(seed)))
	requests := make([]reservation.Request, 0, requestsPerSeed)
	for index := 0; index < requestsPerSeed; index++ {
		slices := 1 + generator.Intn(2)
		memoryMiB := memoryChoicesMiB[generator.Intn(len(memoryChoicesMiB))]
		priority := 0
		var earliestStart int64
		deadline := int64(0)
		if index%4 == 0 {
			priority = 10
			earliestStart = nowMillis + 600_000
		} else {
			earliestStart = nowMillis + leadChoicesMillis[generator.Intn(len(leadChoicesMillis))]
			if index%2 == 1 {
				deadline = nowMillis + 1_200_000
			}
		}
		constraint := topology.Constraint{}
		if index%5 == 2 {
			constraint = topology.Constraint{Node: "zone-b"}
		}
		requestID := fmt.Sprintf("req%02d", index)
		pod := model.Pod{
			ID: "ns/" + requestID, Slices: slices, MemoryMiB: memoryMiB,
			DurationMillis: durationMillis, SubmitMillis: earliestStart,
			DeadlineMillis: deadline, Priority: priority, Tenant: "tenant-a",
		}
		requests = append(requests, reservation.Request{
			ID: requestID, Pod: pod, EarliestStartMillis: earliestStart,
			DurationMillis: durationMillis, TopologyConstraint: constraint,
		})
	}
	return requests
}

func writeCSVFile(path string, header []string, records [][]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, record := range records {
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

var cellHeader = []string{
	"arm", "backfill", "hold_before_ms", "duration_ms", "load_requests", "seeds",
	"placed_mean", "rejected_mean", "deadline_misses_mean", "completed_mean",
	"scheduled_wait_mean_ms", "requested_lead_mean_ms", "idle_gap_mean_ms",
	"backfill_used_mean", "utilization_pct", "commitment_coverage_pct",
	"hold_conflict_count", "hold_conflict_runs", "acquisition_conflict_count",
	"overlap_violations", "duplicate_replan_conflicts", "phantom_replan_conflicts",
	"replan_conflict_count", "replan_rejection_count", "consistency_violations",
	"active_no_hard_end_violations", "wait_paired_vs_current", "wait_cost_ms",
	"deadline_miss_cost", "completion_cost", "idle_gap_cost_ms", "cost_verdict",
	"hold_verdict", "replan_verdict", "invariant_verdict",
}

func writeCellCSV(path string, rows []cellRow) error {
	records := make([][]string, 0, len(rows))
	for _, row := range rows {
		records = append(records, []string{
			row.arm, row.backfill, strconv.FormatInt(row.holdBeforeMillis, 10),
			strconv.FormatInt(row.durationMillis, 10), strconv.Itoa(row.loadRequests),
			strconv.Itoa(row.seeds),
			formatFloat(row.placedMean), formatFloat(row.rejectedMean),
			formatFloat(row.deadlineMissesMean), formatFloat(row.completedMean),
			formatFloat(row.scheduledWaitMeanMillis), formatFloat(row.requestedLeadMeanMillis),
			formatFloat(row.idleGapMeanMillis), formatFloat(row.backfillUsedMean),
			formatFloat(row.utilizationPercent), formatFloat(row.commitmentCoveragePercent),
			strconv.Itoa(row.holdConflictCount), strconv.Itoa(row.holdConflictRuns),
			strconv.Itoa(row.acquisitionConflictCount), strconv.Itoa(row.overlapViolations),
			strconv.Itoa(row.duplicateReplanConflicts), strconv.Itoa(row.phantomReplanConflicts),
			strconv.Itoa(row.replanConflictCount), strconv.Itoa(row.replanRejectionCount),
			strconv.Itoa(row.consistencyViolations), strconv.Itoa(row.activeNoHardEndViolations),
			row.waitPairedVsCurrent, formatFloat(row.waitCostMillis),
			formatFloat(row.deadlineMissCost), formatFloat(row.completionCost),
			formatFloat(row.idleGapCostMillis), row.costVerdict, row.holdVerdict,
			row.replanVerdict, row.invariantVerdict,
		})
	}
	return writeCSVFile(path, cellHeader, records)
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', 3, 64)
}

func armByName(name string) (armSpec, bool) {
	for _, arm := range arms {
		if arm.name == name {
			return arm, true
		}
	}
	return armSpec{}, false
}
