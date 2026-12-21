// Command duration-fairness runs the pre-registered comparison between
// arrival-order FIFO admission, memory-unit service-ledger charging, and two
// duration-aware service-ledger charging policies on two duration profiles. It
// writes a raw CSV and a summary CSV; it does not change production defaults.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/ledger"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

type loadProfile struct {
	name    string
	cards   int
	pods    int
	holdMiB int64
}

var loadProfiles = []loadProfile{
	{name: "light", cards: 80, pods: 500, holdMiB: 256},
	{name: "medium", cards: 40, pods: 1_000, holdMiB: 512},
	{name: "tight", cards: 20, pods: 1_000, holdMiB: 512},
}

const (
	durationShortUniform      = "short-uniform"
	durationLongHeterogeneous = "long-hetero"
)

type durationProfile struct {
	name         string
	drawDuration func(*rand.Rand) int
}

var durationProfiles = []durationProfile{
	{name: durationShortUniform, drawDuration: drawShortUniformDuration},
	{name: durationLongHeterogeneous, drawDuration: drawLongHeterogeneousDuration},
}

const (
	armArrivalOrder          = "fifo"
	armServiceLedgerMemory   = "service_ledger_memory"
	armServiceLedgerEstimate = "service_ledger_estimate"
	armServiceLedgerAccrual  = "service_ledger_accrual"
)

var armNames = []string{
	armArrivalOrder,
	armServiceLedgerMemory,
	armServiceLedgerEstimate,
	armServiceLedgerAccrual,
}

var durationAwareArms = []string{
	armServiceLedgerEstimate,
	armServiceLedgerAccrual,
}

var baselineArms = []string{
	armArrivalOrder,
	armServiceLedgerMemory,
}

var seeds = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

const (
	cardMemoryMiB  = 4_096
	cardSlices     = 8
	cardsPerNode   = 8
	ticks          = 60
	arrivalTicks   = 20
	hiddenTicks    = 10
	sensitiveEvery = 10
	gateMarginMiB  = 128
	deadlineTicks  = 30
	ledgerHalfLife = 10.0
)

const (
	fairnessImprovementThresholdPP = 0.5
	completionWindowTolerancePP    = 0.5
	safetyToleranceFraction        = 0.005
)

var (
	podSizes       = []int64{256, 512, 1_024}
	tenantNames    = []string{"a", "b", "c"}
	tenantPlan     = []string{"a", "a", "a", "a", "a", "b", "b", "b", "c", "c"}
	tenantWeights  = map[string]float64{"a": 5, "b": 3, "c": 2}
	tenantTargets  = map[string]float64{"a": 50, "b": 30, "c": 20}
	scoringWeights = scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}
)

type tracePod struct {
	model.Pod
	index    int
	arrival  int
	duration int
}

type completion struct {
	leaseID   string
	tick      int
	arrival   int
	deadline  int64
	tenant    string
	memoryMiB int64
	duration  int
}

type rawRow struct {
	load                   string
	durationProfile        string
	seed                   int64
	arm                    string
	started                int
	completed              int
	deadlineMisses         int
	throughput             float64
	jobCompletionTimeP50   float64
	jobCompletionTimeP95   float64
	averageActivePods      float64
	maximumActivePods      int
	worstTenantWaitTicks   int
	worstTenantStarvation  int
	waitingPodTicks        int64
	activeGPUDeviation     float64
	completionGPUDeviation float64
	activeDeviationSum     float64
	activeTicks            int
	activeGPUTimeA         int64
	activeGPUTimeB         int64
	activeGPUTimeC         int64
	completedGPUTimeA      int64
	completedGPUTimeB      int64
	completedGPUTimeC      int64
}

type metric struct {
	name   string
	value  func(rawRow) float64
	better string
}

var summaryMetrics = []metric{
	{name: "started", value: func(row rawRow) float64 { return float64(row.started) }, better: "higher"},
	{name: "completed", value: func(row rawRow) float64 { return float64(row.completed) }, better: "higher"},
	{name: "deadline_misses", value: func(row rawRow) float64 { return float64(row.deadlineMisses) }, better: "lower"},
	{name: "throughput_pods_per_tick", value: func(row rawRow) float64 { return row.throughput }, better: "higher"},
	{name: "jct_p50_ticks", value: func(row rawRow) float64 { return row.jobCompletionTimeP50 }, better: "lower"},
	{name: "jct_p95_ticks", value: func(row rawRow) float64 { return row.jobCompletionTimeP95 }, better: "lower"},
	{name: "avg_active_pods", value: func(row rawRow) float64 { return row.averageActivePods }},
	{name: "max_active_pods", value: func(row rawRow) float64 { return float64(row.maximumActivePods) }},
	{name: "worst_tenant_wait_ticks", value: func(row rawRow) float64 { return float64(row.worstTenantWaitTicks) }, better: "lower"},
	{name: "worst_tenant_starvation_ticks", value: func(row rawRow) float64 { return float64(row.worstTenantStarvation) }, better: "lower"},
	{name: "waiting_pod_ticks", value: func(row rawRow) float64 { return float64(row.waitingPodTicks) }, better: "lower"},
	{name: "active_gpu_time_share_dev_pp", value: func(row rawRow) float64 { return row.activeGPUDeviation }, better: "lower"},
	{name: "completion_gpu_time_share_dev_pp", value: func(row rawRow) float64 { return row.completionGPUDeviation }, better: "lower"},
}

var rawHeader = []string{
	"load", "duration_profile", "seed", "arm", "started", "completed",
	"deadline_misses", "throughput_pods_per_tick", "jct_p50_ticks",
	"jct_p95_ticks", "avg_active_pods", "max_active_pods",
	"worst_tenant_wait_ticks", "worst_tenant_starvation_ticks",
	"waiting_pod_ticks", "active_gpu_time_share_dev_pp",
	"completion_gpu_time_share_dev_pp", "active_dev_sum_pp", "active_ticks",
	"active_gpu_time_a_mib_ticks", "active_gpu_time_b_mib_ticks",
	"active_gpu_time_c_mib_ticks", "completed_gpu_time_a_mib_ticks",
	"completed_gpu_time_b_mib_ticks", "completed_gpu_time_c_mib_ticks",
}

type hypothesisVerdict struct {
	name      string
	supported bool
}

func main() {
	outPath := flag.String("out", "experiments/duration-fairness/data/duration-fairness.csv", "raw CSV output")
	summaryPath := flag.String("summary", "experiments/duration-fairness/data/duration-fairness-summary.csv", "summary CSV output")
	flag.Parse()

	rows := runMatrix()
	if err := writeRaw(*outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writeSummary(*summaryPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s and summary to %s\n", len(rows), *outPath, *summaryPath)
}

func runMatrix() []rawRow {
	rows := make([]rawRow, 0, len(loadProfiles)*len(durationProfiles)*len(seeds)*len(armNames))
	for _, load := range loadProfiles {
		for _, profile := range durationProfiles {
			for _, seed := range seeds {
				pods := makePods(load, profile, seed)
				for _, arm := range armNames {
					rows = append(rows, runArm(load, profile, seed, arm, pods))
				}
			}
		}
	}
	return rows
}

func makePods(load loadProfile, profile durationProfile, seed int64) []tracePod {
	generator := rand.New(rand.NewSource(seed))
	pods := make([]tracePod, load.pods)
	for index := range pods {
		size := podSizes[generator.Intn(len(podSizes))]
		duration := profile.drawDuration(generator)
		arrival := index * arrivalTicks / load.pods
		pods[index] = tracePod{
			Pod: model.Pod{
				ID:             fmt.Sprintf("pod-%04d", index),
				Slices:         1,
				MemoryMiB:      size,
				Tenant:         tenantPlan[index%len(tenantPlan)],
				Sensitive:      index%sensitiveEvery == 0,
				DeadlineMillis: int64(arrival + deadlineTicks),
			},
			index:    index,
			arrival:  arrival,
			duration: duration,
		}
	}
	return pods
}

func drawShortUniformDuration(generator *rand.Rand) int {
	return 2 + generator.Intn(9)
}

func drawLongHeterogeneousDuration(generator *rand.Rand) int {
	return longHeterogeneousDurationForBucket(generator.Intn(100))
}

func longHeterogeneousDurationForBucket(bucket int) int {
	switch {
	case bucket < 25:
		return 2 + bucket%4
	case bucket < 55:
		return 6 + (bucket-25)%5
	case bucket < 80:
		return 11 + (bucket-55)%10
	default:
		return 21 + (bucket-80)%10
	}
}

func initialCards(count int, holdMiB int64) []model.Card {
	cards := make([]model.Card, count)
	for index := range cards {
		cards[index] = model.Card{
			ID:               fmt.Sprintf("card-%02d", index),
			Node:             fmt.Sprintf("node-%d", index/cardsPerNode),
			Form:             model.FormTimeSlice,
			SliceCount:       cardSlices,
			MemoryMiB:        cardMemoryMiB,
			DeclaredFreeMiB:  cardMemoryMiB,
			MeasuredFreeMiB:  cardMemoryMiB - holdMiB,
			MeasuredUsedMiB:  holdMiB,
			MeasuredAtMillis: 0,
		}
	}
	return cards
}

func releaseHold(cardDirectory *directory.Directory, tick int, holdMiB int64) {
	cardDirectory.SetTime(int64(tick))
	for _, card := range cardDirectory.Snapshot().Cards {
		cardDirectory.SetMeasured(card.ID, card.MeasuredFreeMiB+holdMiB, card.MeasuredUsedMiB-holdMiB)
	}
}

func isServiceLedgerArm(arm string) bool {
	return arm == armServiceLedgerMemory || arm == armServiceLedgerEstimate || arm == armServiceLedgerAccrual
}

func runArm(load loadProfile, profile durationProfile, seed int64, arm string, pods []tracePod) rawRow {
	cardDirectory := directory.New(initialCards(load.cards, load.holdMiB))
	executor := &execute.Executor{
		Directory: cardDirectory,
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}
	gate := reconcile.Gate{MarginMiB: gateMarginMiB}
	checker := feasibility.Checker{}
	serviceLedger := ledger.NewService(tenantWeights, ledgerHalfLife)

	pending := make([]tracePod, 0, load.pods)
	next := 0
	completions := make([]completion, 0, load.pods)
	startedFlags := make([]bool, len(pods))
	jobCompletionTimes := make([]float64, 0, load.pods)
	activeMemory := make(map[string]int64, len(tenantNames))
	activeGPUTime := make(map[string]int64, len(tenantNames))
	completedGPUTime := make(map[string]int64, len(tenantNames))
	worstWait := make(map[string]int, len(tenantNames))
	worstStarvation := make(map[string]int, len(tenantNames))

	activePodCount := 0
	activeDeviationSum := 0.0
	activeTicks := 0
	startedCount := 0
	completedCount := 0
	deadlineMet := 0
	sumActivePods := 0
	maxActivePods := 0
	waitingPodTicks := int64(0)

	for tick := 0; tick < ticks; tick++ {
		if tick == hiddenTicks {
			releaseHold(cardDirectory, tick, load.holdMiB)
		}
		keep := completions[:0]
		for _, item := range completions {
			if item.tick <= tick {
				executor.Complete(item.leaseID, int64(tick))
				completedCount++
				jobCompletionTimes = append(jobCompletionTimes, float64(item.tick-item.arrival))
				if int64(item.tick) <= item.deadline {
					deadlineMet++
				}
				activeMemory[item.tenant] -= item.memoryMiB
				if activeMemory[item.tenant] <= 0 {
					delete(activeMemory, item.tenant)
				}
				activePodCount--
				completedGPUTime[item.tenant] += item.memoryMiB * int64(item.duration)
				continue
			}
			keep = append(keep, item)
		}
		completions = keep

		for next < len(pods) && pods[next].arrival <= tick {
			pending = append(pending, pods[next])
			next++
		}

		if isServiceLedgerArm(arm) {
			serviceLedger.Decay()
		}

		if len(pending) > 0 {
			retry := make([]tracePod, 0, len(pending))
			tryPod := func(pod tracePod) bool {
				snapshot := cardDirectory.Snapshot()
				decision := replay.Decide("scored", snapshot.Cards, pod.Pod, gate, checker, scoringWeights)
				if !decision.Admitted {
					return false
				}
				placement := model.Placement{Node: decision.Card.Node, CardID: decision.Card.ID}
				created := executor.Bind(pod.Pod, placement, int64(tick))
				if created.ID == "" {
					return false
				}
				completions = append(completions, completion{
					leaseID:   created.ID,
					tick:      tick + pod.duration,
					arrival:   pod.arrival,
					deadline:  pod.DeadlineMillis,
					tenant:    pod.Tenant,
					memoryMiB: pod.MemoryMiB,
					duration:  pod.duration,
				})
				startedCount++
				startedFlags[pod.index] = true
				activeMemory[pod.Tenant] += pod.MemoryMiB
				activePodCount++
				if wait := tick - pod.arrival; wait > worstWait[pod.Tenant] {
					worstWait[pod.Tenant] = wait
				}
				switch arm {
				case armServiceLedgerMemory:
					serviceLedger.Observe(pod.Tenant, pod.MemoryMiB)
				case armServiceLedgerEstimate:
					serviceLedger.Observe(pod.Tenant, pod.MemoryMiB*int64(pod.duration))
				case armServiceLedgerAccrual:
					// Charged at the end of the tick from active occupancy.
				}
				return true
			}
			if arm == armArrivalOrder {
				for _, pod := range pending {
					if !tryPod(pod) {
						retry = append(retry, pod)
					}
				}
			} else {
				orderedTenants := serviceLedger.Order(tenantNames)
				for _, tenant := range orderedTenants {
					for _, pod := range pending {
						if pod.Tenant != tenant {
							continue
						}
						if !tryPod(pod) {
							retry = append(retry, pod)
						}
					}
				}
			}
			pending = retry
		}

		if arm == armServiceLedgerAccrual {
			for _, tenant := range tenantNames {
				if units := activeMemory[tenant]; units > 0 {
					serviceLedger.Observe(tenant, units)
				}
			}
		}

		sumActivePods += activePodCount
		if activePodCount > maxActivePods {
			maxActivePods = activePodCount
		}
		waitingPodTicks += int64(len(pending))
		for _, pod := range pending {
			if age := tick - pod.arrival; age > worstStarvation[pod.Tenant] {
				worstStarvation[pod.Tenant] = age
			}
		}

		totalActiveMemory := int64(0)
		for _, tenant := range tenantNames {
			if units := activeMemory[tenant]; units > 0 {
				totalActiveMemory += units
				activeGPUTime[tenant] += units
			}
		}
		if totalActiveMemory > 0 {
			activeDeviationSum += maximumShareDeviation(activeMemory, tenantTargets)
			activeTicks++
		}
	}

	for index := range pods {
		if startedFlags[index] {
			continue
		}
		wait := ticks - pods[index].arrival
		if wait > worstWait[pods[index].Tenant] {
			worstWait[pods[index].Tenant] = wait
		}
	}

	activeDeviation := 0.0
	if activeTicks > 0 {
		activeDeviation = activeDeviationSum / float64(activeTicks)
	}
	completionDeviation := maximumShareDeviation(completedGPUTime, tenantTargets)
	completionTimeP50, completionTimeP95 := percentiles(jobCompletionTimes)
	deadlinePods := 0
	for _, pod := range pods {
		if pod.DeadlineMillis > 0 {
			deadlinePods++
		}
	}

	return rawRow{
		load:                   load.name,
		durationProfile:        profile.name,
		seed:                   seed,
		arm:                    arm,
		started:                startedCount,
		completed:              completedCount,
		deadlineMisses:         deadlinePods - deadlineMet,
		throughput:             float64(completedCount) / float64(ticks),
		jobCompletionTimeP50:   completionTimeP50,
		jobCompletionTimeP95:   completionTimeP95,
		averageActivePods:      float64(sumActivePods) / float64(ticks),
		maximumActivePods:      maxActivePods,
		worstTenantWaitTicks:   maxTenantValue(worstWait),
		worstTenantStarvation:  maxTenantValue(worstStarvation),
		waitingPodTicks:        waitingPodTicks,
		activeGPUDeviation:     activeDeviation,
		completionGPUDeviation: completionDeviation,
		activeDeviationSum:     activeDeviationSum,
		activeTicks:            activeTicks,
		activeGPUTimeA:         activeGPUTime["a"],
		activeGPUTimeB:         activeGPUTime["b"],
		activeGPUTimeC:         activeGPUTime["c"],
		completedGPUTimeA:      completedGPUTime["a"],
		completedGPUTimeB:      completedGPUTime["b"],
		completedGPUTimeC:      completedGPUTime["c"],
	}
}

func maxTenantValue(values map[string]int) int {
	maximum := 0
	for _, tenant := range tenantNames {
		if values[tenant] > maximum {
			maximum = values[tenant]
		}
	}
	return maximum
}

func maximumShareDeviation(usage map[string]int64, targets map[string]float64) float64 {
	total := int64(0)
	for _, tenant := range tenantNames {
		total += usage[tenant]
	}
	if total <= 0 {
		return 0
	}
	maxDeviation := 0.0
	for _, tenant := range tenantNames {
		share := float64(usage[tenant]) * 100 / float64(total)
		if difference := math.Abs(share - targets[tenant]); difference > maxDeviation {
			maxDeviation = difference
		}
	}
	return maxDeviation
}

func percentiles(values []float64) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	at := func(quantile float64) float64 {
		index := int(math.Round(float64(len(sorted)-1) * quantile))
		if index < 0 {
			index = 0
		}
		if index >= len(sorted) {
			index = len(sorted) - 1
		}
		return sorted[index]
	}
	return at(0.5), at(0.95)
}

func writeRaw(path string, rows []rawRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(rawHeader); err != nil {
		return err
	}
	for _, row := range rows {
		record := []string{
			row.load, row.durationProfile, strconv.FormatInt(row.seed, 10), row.arm,
			strconv.Itoa(row.started), strconv.Itoa(row.completed), strconv.Itoa(row.deadlineMisses),
			formatFloat(row.throughput), formatFloat(row.jobCompletionTimeP50), formatFloat(row.jobCompletionTimeP95),
			formatFloat(row.averageActivePods), strconv.Itoa(row.maximumActivePods),
			strconv.Itoa(row.worstTenantWaitTicks), strconv.Itoa(row.worstTenantStarvation),
			strconv.FormatInt(row.waitingPodTicks, 10),
			formatFloat(row.activeGPUDeviation), formatFloat(row.completionGPUDeviation),
			formatFloat(row.activeDeviationSum), strconv.Itoa(row.activeTicks),
			strconv.FormatInt(row.activeGPUTimeA, 10), strconv.FormatInt(row.activeGPUTimeB, 10), strconv.FormatInt(row.activeGPUTimeC, 10),
			strconv.FormatInt(row.completedGPUTimeA, 10), strconv.FormatInt(row.completedGPUTimeB, 10), strconv.FormatInt(row.completedGPUTimeC, 10),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func writeSummary(path string, rows []rawRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write([]string{
		"load", "duration_profile", "arm", "metric", "mean", "ci_low", "ci_high",
		"direction", "paired_vs_fifo", "paired_vs_memory",
	}); err != nil {
		return err
	}
	byCellArm := make(map[string][]rawRow)
	for _, row := range rows {
		key := row.load + "/" + row.durationProfile + "/" + row.arm
		byCellArm[key] = append(byCellArm[key], row)
	}
	for _, load := range loadProfiles {
		for _, profile := range durationProfiles {
			baselineBySeed := make(map[string]map[int64]rawRow)
			for _, baselineArm := range baselineArms {
				bySeed := make(map[int64]rawRow)
				for _, row := range byCellArm[load.name+"/"+profile.name+"/"+baselineArm] {
					bySeed[row.seed] = row
				}
				baselineBySeed[baselineArm] = bySeed
			}
			for _, arm := range armNames {
				armRows := byCellArm[load.name+"/"+profile.name+"/"+arm]
				for _, summaryMetric := range summaryMetrics {
					values := make([]float64, 0, len(armRows))
					for _, row := range armRows {
						values = append(values, summaryMetric.value(row))
					}
					cellKey := load.name + "/" + profile.name + "/" + arm + "/" + summaryMetric.name
					mean, low, high := summarize(values, cellKey)
					pairedFIFO := "-"
					if arm != armArrivalOrder && summaryMetric.better != "" {
						pairedFIFO = pairedCounts(armRows, baselineBySeed[armArrivalOrder], summaryMetric)
					}
					pairedMemory := "-"
					if arm != armServiceLedgerMemory && summaryMetric.better != "" {
						pairedMemory = pairedCounts(armRows, baselineBySeed[armServiceLedgerMemory], summaryMetric)
					}
					direction := "-"
					switch summaryMetric.better {
					case "higher":
						direction = "higher_is_better"
					case "lower":
						direction = "lower_is_better"
					}
					if err := writer.Write([]string{
						load.name, profile.name, arm, summaryMetric.name,
						formatFloat(mean), formatFloat(low), formatFloat(high),
						direction, pairedFIFO, pairedMemory,
					}); err != nil {
						return err
					}
				}
			}
		}
	}
	writer.Flush()
	return writer.Error()
}

func pairedCounts(armRows []rawRow, baselineBySeed map[int64]rawRow, summaryMetric metric) string {
	better, ties, worse := 0, 0, 0
	for _, row := range armRows {
		baseline, found := baselineBySeed[row.seed]
		if !found {
			continue
		}
		difference := summaryMetric.value(row) - summaryMetric.value(baseline)
		switch {
		case math.Abs(difference) < 1e-9:
			ties++
		case (difference > 0) == (summaryMetric.better == "higher"):
			better++
		default:
			worse++
		}
	}
	return fmt.Sprintf("%d/%d/%d", better, ties, worse)
}

func summarize(values []float64, seedKey string) (mean, low, high float64) {
	if len(values) == 0 {
		return 0, 0, 0
	}
	sum := 0.0
	for _, value := range values {
		sum += value
	}
	mean = sum / float64(len(values))
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(seedKey))
	generator := rand.New(rand.NewSource(int64(hasher.Sum64())))
	const resamples = 10_000
	bootstrap := make([]float64, resamples)
	for index := range bootstrap {
		total := 0.0
		for range values {
			total += values[generator.Intn(len(values))]
		}
		bootstrap[index] = total / float64(len(values))
	}
	sort.Float64s(bootstrap)
	at := func(quantile float64) float64 {
		index := int(math.Round(float64(len(bootstrap)-1) * quantile))
		if index < 0 {
			index = 0
		}
		if index >= len(bootstrap) {
			index = len(bootstrap) - 1
		}
		return bootstrap[index]
	}
	return mean, at(0.025), at(0.975)
}

func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}

func evaluateHypotheses(rows []rawRow, deterministic bool) []hypothesisVerdict {
	byCellArm := make(map[string][]rawRow)
	for _, row := range rows {
		key := row.load + "/" + row.durationProfile + "/" + row.arm
		byCellArm[key] = append(byCellArm[key], row)
	}
	mean := func(load, profile, arm string, value func(rawRow) float64) float64 {
		cellRows := byCellArm[load+"/"+profile+"/"+arm]
		if len(cellRows) == 0 {
			return math.NaN()
		}
		total := 0.0
		for _, row := range cellRows {
			total += value(row)
		}
		return total / float64(len(cellRows))
	}
	activeDeviation := func(row rawRow) float64 { return row.activeGPUDeviation }
	completionDeviation := func(row rawRow) float64 { return row.completionGPUDeviation }
	completedValue := func(row rawRow) float64 { return float64(row.completed) }
	deadlineMissValue := func(row rawRow) float64 { return float64(row.deadlineMisses) }

	h1 := true
	for _, durationArm := range durationAwareArms {
		armMean := mean("tight", durationLongHeterogeneous, durationArm, activeDeviation)
		for _, baseline := range baselineArms {
			baselineMean := mean("tight", durationLongHeterogeneous, baseline, activeDeviation)
			if math.IsNaN(armMean) || math.IsNaN(baselineMean) ||
				baselineMean-armMean < fairnessImprovementThresholdPP-1e-9 {
				h1 = false
			}
		}
	}

	h2 := true
	for _, durationArm := range durationAwareArms {
		armMean := mean("tight", durationLongHeterogeneous, durationArm, completionDeviation)
		for _, baseline := range baselineArms {
			baselineMean := mean("tight", durationLongHeterogeneous, baseline, completionDeviation)
			if math.IsNaN(armMean) || math.IsNaN(baselineMean) ||
				armMean > baselineMean+completionWindowTolerancePP+1e-9 {
				h2 = false
			}
		}
	}

	h3 := true
	for _, load := range loadProfiles {
		tolerance := completionSafetyTolerance(load.name)
		for _, profile := range durationProfiles {
			fifoCompleted := mean(load.name, profile.name, armArrivalOrder, completedValue)
			fifoMisses := mean(load.name, profile.name, armArrivalOrder, deadlineMissValue)
			for _, durationArm := range durationAwareArms {
				armCompleted := mean(load.name, profile.name, durationArm, completedValue)
				armMisses := mean(load.name, profile.name, durationArm, deadlineMissValue)
				if math.IsNaN(armCompleted) || math.IsNaN(armMisses) ||
					armCompleted < fifoCompleted-tolerance-1e-9 ||
					armMisses > fifoMisses+tolerance+1e-9 {
					h3 = false
				}
			}
		}
	}

	h4 := true
	for _, load := range loadProfiles {
		for _, profile := range durationProfiles {
			if load.name == "tight" && profile.name == durationLongHeterogeneous {
				continue
			}
			fifoMean := mean(load.name, profile.name, armArrivalOrder, activeDeviation)
			for _, durationArm := range durationAwareArms {
				armMean := mean(load.name, profile.name, durationArm, activeDeviation)
				if math.IsNaN(fifoMean) || math.IsNaN(armMean) ||
					fifoMean-armMean >= fairnessImprovementThresholdPP-1e-9 {
					h4 = false
				}
			}
		}
	}

	return []hypothesisVerdict{
		{name: "H1", supported: h1},
		{name: "H2", supported: h2},
		{name: "H3", supported: h3},
		{name: "H4", supported: h4},
		{name: "H5", supported: deterministic},
	}
}

func completionSafetyTolerance(loadName string) float64 {
	for _, load := range loadProfiles {
		if load.name == loadName {
			return math.Ceil(float64(load.pods) * safetyToleranceFraction)
		}
	}
	return math.Ceil(math.NaN())
}
