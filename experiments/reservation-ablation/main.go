// Command reservation-ablation runs the pre-registered reservation planning
// ablation and the separate lease reclaim grid. It writes deterministic CSV
// artifacts and does not run upstream schedulers or touch a cluster.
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
	nowMillis             = int64(1_000_000)
	horizonMillis         = int64(1_200_000)
	deadlineOffsetMillis  = int64(900_000)
	anchorLeadMillis      = int64(600_000)
	gateMarginMiB         = int64(256)
	maxSampleAgeMillis    = int64(10_000)
	requestsPerSeed       = 12
	defaultOutputPath     = "experiments/reservation-ablation/data/reservation-ablation.csv"
	defaultRunsOutputPath = "experiments/reservation-ablation/data/reservation-ablation-runs.csv"
	defaultReclaimPath    = "experiments/reservation-ablation/data/reservation-ablation-reclaim.csv"
)

var (
	leadChoices                       = []int64{0, 60_000, 180_000, 300_000, 600_000}
	memoryChoicesMiB                  = []int64{2_048, 4_096, 6_144}
	seeds                             = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	holdBeforeLevelsMillis            = []int64{60_000, 300_000, 600_000}
	durationLevelsMillis              = []int64{60_000, 300_000, 600_000}
	loadLevels                        = []int{4, 8, 12}
	backfillArms                      = []backfillArm{{name: "on", disable: false}, {name: "off", disable: true}}
	reclaimIdleAfterMillis            = []int64{1_000, 5_000, 10_000}
	reclaimHeartbeatDelayLevelsMillis = []int64{0, 1_000, 3_000}
)

type backfillArm struct {
	name    string
	disable bool
}

type scenario struct {
	cards       []model.Card
	devices     []placement.Device
	leases      []model.Lease
	commitments []reservation.Commitment
	topology    *topology.Topology
}

type runRow struct {
	backfill                  string
	holdBeforeMillis          int64
	durationMillis            int64
	loadRequests              int
	seed                      int64
	requests                  int
	placed                    int
	rejected                  int
	deadlineMisses            int
	scheduledWaitMeanMillis   float64
	requestedLeadMeanMillis   float64
	idleGapMeanMillis         float64
	backfillUsedCount         int
	utilizationPercent        float64
	commitmentCoveragePercent float64
	overlapViolations         int
	consistencyViolations     int
	activeNoHardEndViolations int
}

type cellRow struct {
	backfill                  string
	holdBeforeMillis          int64
	durationMillis            int64
	loadRequests              int
	seeds                     int
	placedMean                float64
	rejectedMean              float64
	deadlineMissesMean        float64
	scheduledWaitMeanMillis   float64
	requestedLeadMeanMillis   float64
	idleGapMeanMillis         float64
	backfillUsedMean          float64
	utilizationPercent        float64
	commitmentCoveragePercent float64
	overlapViolations         int
	consistencyViolations     int
	activeNoHardEndViolations int
	waitPairedVsNoBackfill    string
	h1WaitVerdict             string
	invariantVerdict          string
}

type reclaimRow struct {
	idleAfterMillis               int64
	heartbeatDelayMillis          int64
	legacyReclaimed               int
	legacyReclaimProbe            string
	legacyReclaimElapsedMillis    int64
	legacyReclaimLatencyMillis    int64
	exactDevicePrematureReclaims  int
	preallocatedPrematureReclaims int
	protectedPrematureReclaims    int
	verdict                       string
}

func main() {
	outPath := flag.String("out", defaultOutputPath, "summary CSV output")
	runsPath := flag.String("runs-out", defaultRunsOutputPath, "per-run CSV output")
	reclaimPath := flag.String("reclaim-out", defaultReclaimPath, "reclaim grid CSV output")
	flag.Parse()

	fixed, err := buildScenario()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	runs := runGrid(fixed)
	if err := writeRunCSV(*runsPath, runs); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	cells := summarizeGrid(runs)
	if err := writeCellCSV(*outPath, cells); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	reclaimRows, err := runReclaimGrid()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writeReclaimCSV(*reclaimPath, reclaimRows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d summary rows to %s, %d run rows to %s, %d reclaim rows to %s\n",
		len(cells), *outPath, len(runs), *runsPath, len(reclaimRows), *reclaimPath)
}

func buildScenario() (scenario, error) {
	cardIDs := []string{"node-a/card-0", "node-a/card-1", "node-b/card-0", "node-b/card-1"}
	nodes := []string{"node-a", "node-a", "node-b", "node-b"}
	cards := make([]model.Card, 0, len(cardIDs))
	for index, cardID := range cardIDs {
		cards = append(cards, freshCard(cardID, nodes[index]))
	}
	devices := []placement.Device{
		{PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
		{PoolID: "node-a", DeviceID: "gpu-1", CardID: "node-a/card-1", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
		{PoolID: "node-b", DeviceID: "gpu-2", CardID: "node-b/card-0", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
		{PoolID: "node-b", DeviceID: "gpu-3", CardID: "node-b/card-1", CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true},
	}
	leases := []model.Lease{
		{
			ID: "lease-active-unbounded", PodID: "ns/old-unbounded", PodUID: "uid-old-unbounded",
			Placement:   model.Placement{Node: "node-a", CardID: "node-a/card-0"},
			State:       model.LeaseActive,
			StartMillis: nowMillis - 60_000, ActivationMillis: nowMillis - 60_000,
			ScheduledStartMillis: nowMillis - 60_000, ScheduledEndMillis: nowMillis + 900_000,
			DurationMillis: 900_000, DeviceID: "node-a/gpu-0", Source: "dra",
			ClaimID: "default/claim-unbounded", AllocationID: "alloc-unbounded", ClaimUID: "uid-claim-unbounded",
			Slices: 4, MemoryMiB: 8_192, LastActiveMillis: nowMillis - 60_000,
		},
		{
			ID: "lease-pending-held", PodID: "ns/held", PodUID: "uid-held",
			Placement:            model.Placement{Node: "node-a", CardID: "node-a/card-1"},
			State:                model.LeasePending,
			StartMillis:          nowMillis - 10_000,
			ScheduledStartMillis: nowMillis + 120_000, ScheduledEndMillis: nowMillis + 600_000,
			DurationMillis: 480_000, DeviceID: "node-a/gpu-1", Source: "reservation",
			ClaimID: "default/claim-held", AllocationID: "alloc-held", ClaimUID: "uid-claim-held",
			Slices: 2, MemoryMiB: 4_096, LastActiveMillis: nowMillis - 10_000,
		},
		{
			ID: "lease-active-bounded", PodID: "ns/old-bounded", PodUID: "uid-old-bounded",
			Placement:   model.Placement{Node: "node-b", CardID: "node-b/card-1"},
			State:       model.LeaseActive,
			StartMillis: nowMillis - 120_000, ActivationMillis: nowMillis - 120_000,
			ScheduledStartMillis: nowMillis - 120_000, ScheduledEndMillis: nowMillis + 180_000,
			HardEndMillis: nowMillis + 180_000, DurationMillis: 300_000,
			DeviceID: "node-b/gpu-3", Source: "dra",
			ClaimID: "default/claim-bounded", AllocationID: "alloc-bounded", ClaimUID: "uid-claim-bounded",
			Slices: 2, MemoryMiB: 4_096, LastActiveMillis: nowMillis - 120_000,
		},
	}
	commitments := []reservation.Commitment{{
		ID: "locked-gap", CardID: "node-b/card-0", DeviceID: "node-b/gpu-2",
		StartMillis: nowMillis + 120_000, EndMillis: nowMillis + 420_000,
		Slices: 2, MemoryMiB: 4_096,
	}}
	compiledTopology, err := topology.New(topology.Spec{
		Endpoints: []topology.Endpoint{
			{ID: "node-a/card-0", Node: "node-a", Switch: "switch-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "node-a/card-1", Node: "node-a", Switch: "switch-a", Rack: "rack-a", Domain: "domain-a"},
			{ID: "node-b/card-0", Node: "node-b", Switch: "switch-b", Rack: "rack-b", Domain: "domain-a"},
			{ID: "node-b/card-1", Node: "node-b", Switch: "switch-b", Rack: "rack-b", Domain: "domain-a"},
		},
	})
	if err != nil {
		return scenario{}, fmt.Errorf("reservation-ablation: build topology: %w", err)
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
	_, _ = fmt.Fprintf(hash, "reservation-ablation/%d", seed)
	return int64(hash.Sum64())
}

func buildRequests(seed int64, durationMillis int64) []reservation.Request {
	generator := rand.New(rand.NewSource(seedFor(seed)))
	requests := make([]reservation.Request, 0, requestsPerSeed)
	for index := 0; index < requestsPerSeed; index++ {
		slices := 1 + generator.Intn(2)
		memoryMiB := memoryChoicesMiB[generator.Intn(len(memoryChoicesMiB))]
		priority := 0
		earliestStart := nowMillis
		deadline := int64(0)
		if index%4 == 0 {
			priority = 10
			earliestStart = nowMillis + anchorLeadMillis
		} else {
			earliestStart = nowMillis + leadChoices[generator.Intn(len(leadChoices))]
			if index%2 == 1 {
				deadline = nowMillis + deadlineOffsetMillis
			}
		}
		constraint := topology.Constraint{}
		if index%5 == 2 {
			constraint = topology.Constraint{Node: "node-b"}
		}
		requestID := fmt.Sprintf("r%02d", index)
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

var runHeader = []string{
	"backfill", "hold_before_ms", "duration_ms", "load_requests", "seed",
	"requests", "placed", "rejected", "deadline_misses",
	"scheduled_wait_mean_ms", "requested_lead_mean_ms", "idle_gap_mean_ms",
	"backfill_used_count", "utilization_pct", "commitment_coverage_pct",
	"overlap_violations", "consistency_violations", "active_no_hard_end_violations",
}

func writeRunCSV(path string, rows []runRow) error {
	records := make([][]string, 0, len(rows))
	for _, row := range rows {
		records = append(records, []string{
			row.backfill, strconv.FormatInt(row.holdBeforeMillis, 10), strconv.FormatInt(row.durationMillis, 10),
			strconv.Itoa(row.loadRequests), strconv.FormatInt(row.seed, 10),
			strconv.Itoa(row.requests), strconv.Itoa(row.placed), strconv.Itoa(row.rejected), strconv.Itoa(row.deadlineMisses),
			formatFloat(row.scheduledWaitMeanMillis), formatFloat(row.requestedLeadMeanMillis), formatFloat(row.idleGapMeanMillis),
			strconv.Itoa(row.backfillUsedCount), formatFloat(row.utilizationPercent), formatFloat(row.commitmentCoveragePercent),
			strconv.Itoa(row.overlapViolations), strconv.Itoa(row.consistencyViolations), strconv.Itoa(row.activeNoHardEndViolations),
		})
	}
	return writeCSVFile(path, runHeader, records)
}

var cellHeader = []string{
	"backfill", "hold_before_ms", "duration_ms", "load_requests", "seeds",
	"placed_mean", "rejected_mean", "deadline_misses_mean",
	"scheduled_wait_mean_ms", "requested_lead_mean_ms", "idle_gap_mean_ms",
	"backfill_used_mean", "utilization_pct", "commitment_coverage_pct",
	"overlap_violations", "consistency_violations", "active_no_hard_end_violations",
	"wait_paired_vs_no_backfill", "h1_wait_verdict", "invariant_verdict",
}

func writeCellCSV(path string, rows []cellRow) error {
	records := make([][]string, 0, len(rows))
	for _, row := range rows {
		records = append(records, []string{
			row.backfill, strconv.FormatInt(row.holdBeforeMillis, 10), strconv.FormatInt(row.durationMillis, 10),
			strconv.Itoa(row.loadRequests), strconv.Itoa(row.seeds),
			formatFloat(row.placedMean), formatFloat(row.rejectedMean), formatFloat(row.deadlineMissesMean),
			formatFloat(row.scheduledWaitMeanMillis), formatFloat(row.requestedLeadMeanMillis), formatFloat(row.idleGapMeanMillis),
			formatFloat(row.backfillUsedMean), formatFloat(row.utilizationPercent), formatFloat(row.commitmentCoveragePercent),
			strconv.Itoa(row.overlapViolations), strconv.Itoa(row.consistencyViolations), strconv.Itoa(row.activeNoHardEndViolations),
			row.waitPairedVsNoBackfill, row.h1WaitVerdict, row.invariantVerdict,
		})
	}
	return writeCSVFile(path, cellHeader, records)
}

var reclaimHeader = []string{
	"idle_after_ms", "heartbeat_delay_ms", "legacy_reclaimed", "legacy_reclaim_probe",
	"legacy_reclaim_elapsed_ms", "legacy_reclaim_latency_ms",
	"exact_device_premature_reclaims", "preallocated_premature_reclaims",
	"protected_premature_reclaims", "verdict",
}

func writeReclaimCSV(path string, rows []reclaimRow) error {
	records := make([][]string, 0, len(rows))
	for _, row := range rows {
		records = append(records, []string{
			strconv.FormatInt(row.idleAfterMillis, 10), strconv.FormatInt(row.heartbeatDelayMillis, 10),
			strconv.Itoa(row.legacyReclaimed), row.legacyReclaimProbe,
			strconv.FormatInt(row.legacyReclaimElapsedMillis, 10), strconv.FormatInt(row.legacyReclaimLatencyMillis, 10),
			strconv.Itoa(row.exactDevicePrematureReclaims), strconv.Itoa(row.preallocatedPrematureReclaims),
			strconv.Itoa(row.protectedPrematureReclaims), row.verdict,
		})
	}
	return writeCSVFile(path, reclaimHeader, records)
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', 3, 64)
}
