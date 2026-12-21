// Command recovery-comparison runs the pre-registered comparison between
// optimistic declared admission, post-hoc reclaim, a pre-bind reconciliation
// gate, and the gate plus a terminal lifecycle contract. It writes a
// deterministic CSV; it does not run upstream schedulers, a real GPU, or a
// cluster.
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

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	ticks                             = 60
	arrivalTicks                      = 20
	deadlineTicks                     = 35
	cardMemoryMiB               int64 = 4096
	cardSliceCount                    = 8
	gateMarginMiB               int64 = 512
	telemetryRefreshTicks             = 2
	hiddenPeriodTicks                 = 16
	hiddenWindowTicks                 = 8
	reconcilePeriodTicks              = 4
	recoveryDelayTicks                = 2
	podGoneEvidenceDelayTicks         = 1
	unprepareEvidenceDelayTicks       = 2
	logicalClockStepMillis      int64 = 1000
	maxSampleAgeTicks                 = 2
)

type loadLevel struct {
	name      string
	cardCount int
	podCount  int
	hiddenMiB int64
}

var loadLevels = []loadLevel{
	{name: "light", cardCount: 8, podCount: 80, hiddenMiB: 256},
	{name: "medium", cardCount: 6, podCount: 140, hiddenMiB: 384},
	{name: "heavy", cardCount: 4, podCount: 200, hiddenMiB: 512},
}

var armNames = []string{"declared_only", "posthoc_reclaim", "gate", "gate_contract"}

var seedList = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

type tracePod struct {
	pod           model.Pod
	arrivalTick   int
	durationTicks int
	deadlineTick  int
}

type trace struct {
	load         loadLevel
	seed         int64
	pods         []tracePod
	hiddenByCard [][]int64
}

type rawRow struct {
	Load                                        string
	Seed                                        int64
	Arm                                         string
	Started                                     int
	StartupFailures                             int
	UnsafeOccupancyCardTicks                    int
	RecoveryEvents                              int
	RecoveryLatencyTicks                        int
	CapacityReturnedMiB                         int64
	UtilizationPercent                          float64
	Completed                                   int
	DeadlineMisses                              int
	WaitingPodTicks                             int64
	DuplicateDeviceViolations                   int
	PrematureReleaseViolations                  int
	DuplicateDeviceOrPrematureReleaseViolations int
}

var csvHeader = []string{
	"load", "seed", "arm", "started", "startup_failures",
	"unsafe_occupancy_card_ticks", "recovery_events", "recovery_latency_ticks",
	"capacity_returned_mib", "utilization_pct", "completed", "deadline_misses",
	"waiting_pod_ticks", "duplicate_device_violations",
	"premature_release_violations",
	"duplicate_device_or_premature_release_violations",
}

type slotState struct {
	occupied             bool
	heldForEvidence      bool
	memoryMiB            int64
	slices               int
	evidenceCompleteTick int
}

type cardState struct {
	id                 string
	node               string
	memoryMiB          int64
	sliceCount         int
	hiddenByTick       []int64
	hiddenSampleMiB    int64
	committedMemoryMiB int64
	committedSlices    int
	activeMemoryMiB    int64
	activeSlices       int
	slots              []slotState
	unsafeEpisodeStart int
	recoveryScheduled  bool
	recoveryTick       int
}

type podStatus int

const (
	podPending podStatus = iota
	podRunning
	podCompleted
	podEvicted
)

type podState struct {
	status         podStatus
	cardIndex      int
	slotIndex      int
	leaseID        string
	bindTick       int
	endTick        int
	completionTick int
}

type heldRelease struct {
	dueTick   int
	cardIndex int
	slotIndex int
	podIndex  int
	leaseID   string
	memoryMiB int64
	slices    int
}

type simulation struct {
	trace          trace
	arm            string
	contract       bool
	posthoc        bool
	cards          []cardState
	pods           []podState
	pending        []int
	nextArrival    int
	leases         *lease.Manager
	heldReleases   []heldRelease
	sampleTick     int
	utilizationSum float64
	result         rawRow
}

type hypothesisVerdict struct {
	Name      string
	Supported bool
}

func main() {
	outPath := flag.String("out", "experiments/recovery-comparison/data/recovery-comparison.csv", "CSV output path")
	flag.Parse()

	rows := runExperiment()
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintf(os.Stderr, "recovery-comparison: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func runExperiment() []rawRow {
	rows := make([]rawRow, 0, len(loadLevels)*len(seedList)*len(armNames))
	for _, load := range loadLevels {
		for _, seed := range seedList {
			generated := buildTrace(load, seed)
			for _, arm := range armNames {
				rows = append(rows, runArm(generated, arm))
			}
		}
	}
	return rows
}

func buildTrace(load loadLevel, seed int64) trace {
	random := rand.New(rand.NewSource(seedFor(load.name, seed)))
	sizes := []int64{512, 1024, 1536, 2048}
	tenantPlan := []string{
		"tenant-a", "tenant-a", "tenant-a", "tenant-a", "tenant-a",
		"tenant-b", "tenant-b", "tenant-b", "tenant-c", "tenant-c",
	}
	pods := make([]tracePod, load.podCount)
	for index := range pods {
		size := sizes[random.Intn(len(sizes))]
		duration := 4 + random.Intn(7)
		arrival := index * arrivalTicks / load.podCount
		deadline := arrival + deadlineTicks
		pods[index] = tracePod{
			pod: model.Pod{
				ID:             fmt.Sprintf("pod-%03d", index),
				Slices:         1,
				MemoryMiB:      size,
				DurationMillis: int64(duration),
				SubmitMillis:   int64(arrival),
				DeadlineMillis: int64(deadline),
				Tenant:         tenantPlan[index%len(tenantPlan)],
				Sensitive:      index%10 == 0,
			},
			arrivalTick:   arrival,
			durationTicks: duration,
			deadlineTick:  deadline,
		}
	}
	hiddenByCard := make([][]int64, load.cardCount)
	for cardIndex := range hiddenByCard {
		values := make([]int64, ticks)
		phase := (int(seed)*3 + cardIndex*5) % hiddenPeriodTicks
		for tick := 0; tick < ticks; tick++ {
			if ((tick - phase + hiddenPeriodTicks) % hiddenPeriodTicks) < hiddenWindowTicks {
				values[tick] = load.hiddenMiB
			}
		}
		hiddenByCard[cardIndex] = values
	}
	return trace{load: load, seed: seed, pods: pods, hiddenByCard: hiddenByCard}
}

func seedFor(loadName string, seed int64) int64 {
	hash := fnv.New64a()
	fmt.Fprintf(hash, "%s/%d", loadName, seed)
	return int64(hash.Sum64())
}

func newSimulation(generated trace, arm string) *simulation {
	cards := make([]cardState, len(generated.hiddenByCard))
	for cardIndex := range cards {
		slots := make([]slotState, cardSliceCount)
		cards[cardIndex] = cardState{
			id:                 fmt.Sprintf("card-%02d", cardIndex),
			node:               fmt.Sprintf("node-%d", cardIndex/4),
			memoryMiB:          cardMemoryMiB,
			sliceCount:         cardSliceCount,
			hiddenByTick:       generated.hiddenByCard[cardIndex],
			slots:              slots,
			unsafeEpisodeStart: -1,
		}
	}
	pods := make([]podState, len(generated.pods))
	for podIndex := range pods {
		pods[podIndex] = podState{
			status:    podPending,
			cardIndex: -1,
			slotIndex: -1,
		}
	}
	return &simulation{
		trace:    generated,
		arm:      arm,
		contract: arm == "gate_contract",
		posthoc:  arm == "posthoc_reclaim",
		cards:    cards,
		pods:     pods,
		leases:   lease.New(),
		result: rawRow{
			Load: generated.load.name,
			Seed: generated.seed,
			Arm:  arm,
		},
	}
}

func runArm(generated trace, arm string) rawRow {
	sim := newSimulation(generated, arm)
	for tick := 0; tick < ticks; tick++ {
		sim.addArrivals(tick)
		sim.refreshTelemetry(tick)
		sim.processHeldReleases(tick)
		sim.processCompletions(tick)
		sim.processRecovery(tick)
		sim.admitPending(tick)
		sim.sample(tick)
	}
	sim.finish()
	return sim.result
}

func (sim *simulation) addArrivals(tick int) {
	for sim.nextArrival < len(sim.trace.pods) && sim.trace.pods[sim.nextArrival].arrivalTick <= tick {
		sim.pending = append(sim.pending, sim.nextArrival)
		sim.nextArrival++
	}
}

func (sim *simulation) refreshTelemetry(tick int) {
	if tick%telemetryRefreshTicks != 0 {
		return
	}
	for cardIndex := range sim.cards {
		sim.cards[cardIndex].hiddenSampleMiB = sim.cards[cardIndex].hiddenByTick[tick]
	}
	sim.sampleTick = tick
}

func (sim *simulation) processHeldReleases(tick int) {
	if len(sim.heldReleases) == 0 {
		return
	}
	remaining := make([]heldRelease, 0, len(sim.heldReleases))
	for _, release := range sim.heldReleases {
		if release.dueTick > tick {
			remaining = append(remaining, release)
			continue
		}
		card := &sim.cards[release.cardIndex]
		slot := &card.slots[release.slotIndex]
		if !slot.occupied || !slot.heldForEvidence {
			continue
		}
		if tick < slot.evidenceCompleteTick {
			remaining = append(remaining, release)
			continue
		}
		slot.occupied = false
		slot.heldForEvidence = false
		slot.memoryMiB = 0
		slot.slices = 0
		slot.evidenceCompleteTick = tick
		card.committedMemoryMiB -= release.memoryMiB
		card.committedSlices -= release.slices
		sim.result.CapacityReturnedMiB += release.memoryMiB
		sim.leases.Release(release.leaseID, model.LeaseReleased, int64(tick))
	}
	sim.heldReleases = remaining
}

func (sim *simulation) processCompletions(tick int) {
	for podIndex := range sim.pods {
		state := &sim.pods[podIndex]
		if state.status != podRunning || state.endTick > tick {
			continue
		}
		sim.terminatePod(tick, podIndex, false)
	}
}

func (sim *simulation) processRecovery(tick int) {
	if !sim.posthoc {
		return
	}
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		if !card.recoveryScheduled || card.recoveryTick > tick {
			continue
		}
		card.recoveryScheduled = false
		if card.activeMemoryMiB+card.hiddenByTick[tick] > card.memoryMiB {
			sim.evictUntilSafe(cardIndex, tick)
		}
	}
	if tick%reconcilePeriodTicks != 0 {
		return
	}
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		if card.recoveryScheduled {
			continue
		}
		if card.activeMemoryMiB+card.hiddenByTick[tick] <= card.memoryMiB {
			continue
		}
		if card.unsafeEpisodeStart < 0 {
			card.unsafeEpisodeStart = tick
		}
		card.recoveryScheduled = true
		card.recoveryTick = tick + recoveryDelayTicks
	}
}

func (sim *simulation) evictUntilSafe(cardIndex, tick int) {
	card := &sim.cards[cardIndex]
	victims := make([]int, 0)
	for podIndex := range sim.pods {
		state := sim.pods[podIndex]
		if state.status == podRunning && state.cardIndex == cardIndex {
			victims = append(victims, podIndex)
		}
	}
	sort.Slice(victims, func(left, right int) bool {
		leftPod := sim.trace.pods[victims[left]].pod
		rightPod := sim.trace.pods[victims[right]].pod
		if leftPod.MemoryMiB != rightPod.MemoryMiB {
			return leftPod.MemoryMiB > rightPod.MemoryMiB
		}
		leftBind := sim.pods[victims[left]].bindTick
		rightBind := sim.pods[victims[right]].bindTick
		if leftBind != rightBind {
			return leftBind > rightBind
		}
		return victims[left] < victims[right]
	})
	for _, podIndex := range victims {
		if card.activeMemoryMiB+card.hiddenByTick[tick] <= card.memoryMiB {
			break
		}
		latency := 0
		if card.unsafeEpisodeStart >= 0 && tick >= card.unsafeEpisodeStart {
			latency = tick - card.unsafeEpisodeStart
		}
		sim.terminatePod(tick, podIndex, true)
		sim.result.RecoveryEvents++
		sim.result.RecoveryLatencyTicks += latency
	}
	if card.activeMemoryMiB+card.hiddenByTick[tick] <= card.memoryMiB {
		card.unsafeEpisodeStart = -1
	}
}

func (sim *simulation) admitPending(tick int) {
	if len(sim.pending) == 0 {
		return
	}
	remaining := make([]int, 0, len(sim.pending))
	for _, podIndex := range sim.pending {
		cardIndex, startupFailure := sim.chooseCard(tick, podIndex)
		if startupFailure {
			sim.result.StartupFailures++
			remaining = append(remaining, podIndex)
			continue
		}
		if cardIndex < 0 {
			remaining = append(remaining, podIndex)
			continue
		}
		if !sim.trueStartupFits(cardIndex, podIndex, tick) {
			sim.result.StartupFailures++
			remaining = append(remaining, podIndex)
			continue
		}
		slotIndex := sim.firstFreeSlot(cardIndex)
		if slotIndex < 0 {
			remaining = append(remaining, podIndex)
			continue
		}
		if !sim.bindPod(tick, podIndex, cardIndex, slotIndex) {
			remaining = append(remaining, podIndex)
		}
	}
	sim.pending = remaining
}

func (sim *simulation) chooseCard(tick, podIndex int) (int, bool) {
	pod := sim.trace.pods[podIndex]
	switch sim.arm {
	case "declared_only", "posthoc_reclaim":
		checker := feasibility.Checker{}
		declaredFit := false
		for cardIndex := range sim.cards {
			card := &sim.cards[cardIndex]
			if !checker.Check(pod.pod, sim.declaredCardView(card)).Admit {
				continue
			}
			declaredFit = true
			if sim.trueStartupFits(cardIndex, podIndex, tick) {
				return cardIndex, false
			}
		}
		return -1, declaredFit
	case "gate", "gate_contract":
		gate := sim.gate(tick)
		checker := feasibility.Checker{}
		for cardIndex := range sim.cards {
			card := &sim.cards[cardIndex]
			view := sim.measuredCardView(card)
			if !gate.Check(pod.pod, view).Admit {
				continue
			}
			if !checker.Check(pod.pod, view).Admit {
				continue
			}
			return cardIndex, false
		}
		return -1, false
	default:
		return -1, false
	}
}

func (sim *simulation) declaredCardView(card *cardState) model.Card {
	declaredFree := card.memoryMiB - card.committedMemoryMiB
	if declaredFree < 0 {
		declaredFree = 0
	}
	usedMemory := card.memoryMiB - declaredFree
	return model.Card{
		ID:               card.id,
		Node:             card.node,
		Form:             model.FormTimeSlice,
		SliceCount:       card.sliceCount,
		UsedSlices:       card.committedSlices,
		MemoryMiB:        card.memoryMiB,
		DeclaredFreeMiB:  declaredFree,
		MeasuredFreeMiB:  declaredFree,
		MeasuredUsedMiB:  usedMemory,
		MeasuredAtMillis: millis(sim.sampleTick),
	}
}

func (sim *simulation) measuredCardView(card *cardState) model.Card {
	measuredFree := card.memoryMiB - card.hiddenSampleMiB - card.committedMemoryMiB
	if measuredFree < 0 {
		measuredFree = 0
	}
	if measuredFree > card.memoryMiB {
		measuredFree = card.memoryMiB
	}
	declaredFree := card.memoryMiB - card.committedMemoryMiB
	if declaredFree < 0 {
		declaredFree = 0
	}
	return model.Card{
		ID:               card.id,
		Node:             card.node,
		Form:             model.FormTimeSlice,
		SliceCount:       card.sliceCount,
		UsedSlices:       card.committedSlices,
		MemoryMiB:        card.memoryMiB,
		DeclaredFreeMiB:  declaredFree,
		MeasuredFreeMiB:  measuredFree,
		MeasuredUsedMiB:  card.memoryMiB - measuredFree,
		MeasuredAtMillis: millis(sim.sampleTick),
	}
}

func (sim *simulation) gate(tick int) reconcile.Gate {
	return reconcile.Gate{
		MarginMiB:    gateMarginMiB,
		MaxAgeMillis: maxSampleAgeTicks * logicalClockStepMillis,
		NowMillis:    millis(tick),
	}
}

func (sim *simulation) trueStartupFits(cardIndex, podIndex, tick int) bool {
	card := &sim.cards[cardIndex]
	pod := sim.trace.pods[podIndex].pod
	if card.activeSlices+pod.Slices > card.sliceCount {
		return false
	}
	return card.activeMemoryMiB+card.hiddenByTick[tick]+pod.MemoryMiB <= card.memoryMiB
}

func (sim *simulation) firstFreeSlot(cardIndex int) int {
	slots := sim.cards[cardIndex].slots
	for slotIndex := range slots {
		if !slots[slotIndex].occupied {
			return slotIndex
		}
	}
	return -1
}

func (sim *simulation) bindPod(tick, podIndex, cardIndex, slotIndex int) bool {
	card := &sim.cards[cardIndex]
	slot := &card.slots[slotIndex]
	podTrace := sim.trace.pods[podIndex]
	if tick < slot.evidenceCompleteTick {
		sim.result.DuplicateDeviceViolations++
	}
	slot.occupied = true
	slot.heldForEvidence = false
	slot.memoryMiB = podTrace.pod.MemoryMiB
	slot.slices = podTrace.pod.Slices
	slot.evidenceCompleteTick = 0
	card.committedMemoryMiB += podTrace.pod.MemoryMiB
	card.committedSlices += podTrace.pod.Slices
	card.activeMemoryMiB += podTrace.pod.MemoryMiB
	card.activeSlices += podTrace.pod.Slices

	placement := model.Placement{Node: card.node, CardID: card.id}
	leaseRecord := sim.leases.Acquire(podTrace.pod, placement, int64(tick))
	if leaseRecord.ID == "" {
		slot.occupied = false
		slot.memoryMiB = 0
		slot.slices = 0
		card.committedMemoryMiB -= podTrace.pod.MemoryMiB
		card.committedSlices -= podTrace.pod.Slices
		card.activeMemoryMiB -= podTrace.pod.MemoryMiB
		card.activeSlices -= podTrace.pod.Slices
		return false
	}
	sim.result.Started++
	sim.pods[podIndex] = podState{
		status:         podRunning,
		cardIndex:      cardIndex,
		slotIndex:      slotIndex,
		leaseID:        leaseRecord.ID,
		bindTick:       tick,
		endTick:        tick + podTrace.durationTicks,
		completionTick: -1,
	}
	return true
}

func (sim *simulation) terminatePod(tick, podIndex int, evicted bool) {
	state := &sim.pods[podIndex]
	card := &sim.cards[state.cardIndex]
	slot := &card.slots[state.slotIndex]
	podTrace := sim.trace.pods[podIndex]
	card.activeMemoryMiB -= podTrace.pod.MemoryMiB
	card.activeSlices -= podTrace.pod.Slices
	evidenceDue := evidenceCompleteTick(tick)
	slot.evidenceCompleteTick = evidenceDue

	if evicted {
		state.status = podEvicted
		state.completionTick = tick
	} else {
		state.status = podCompleted
		state.completionTick = tick
		sim.result.Completed++
	}

	if sim.contract && !evicted {
		slot.heldForEvidence = true
		sim.heldReleases = append(sim.heldReleases, heldRelease{
			dueTick:   evidenceDue,
			cardIndex: state.cardIndex,
			slotIndex: state.slotIndex,
			podIndex:  podIndex,
			leaseID:   state.leaseID,
			memoryMiB: podTrace.pod.MemoryMiB,
			slices:    podTrace.pod.Slices,
		})
		return
	}

	slot.occupied = false
	slot.heldForEvidence = false
	slot.memoryMiB = 0
	slot.slices = 0
	card.committedMemoryMiB -= podTrace.pod.MemoryMiB
	card.committedSlices -= podTrace.pod.Slices
	sim.result.CapacityReturnedMiB += podTrace.pod.MemoryMiB
	targetState := model.LeaseReleased
	if evicted {
		targetState = model.LeaseFailed
	}
	sim.leases.Release(state.leaseID, targetState, int64(tick))
	if tick < evidenceDue {
		sim.result.PrematureReleaseViolations++
	}
}

func (sim *simulation) sample(tick int) {
	activeTotal := int64(0)
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		activeTotal += card.activeMemoryMiB
		if card.activeMemoryMiB+card.hiddenByTick[tick] > card.memoryMiB {
			sim.result.UnsafeOccupancyCardTicks++
			if card.unsafeEpisodeStart < 0 {
				card.unsafeEpisodeStart = tick
			}
		} else {
			card.unsafeEpisodeStart = -1
			card.recoveryScheduled = false
		}
	}
	totalMemory := int64(len(sim.cards)) * cardMemoryMiB
	if totalMemory > 0 {
		sim.utilizationSum += float64(activeTotal) / float64(totalMemory) * 100
	}
	sim.result.WaitingPodTicks += int64(len(sim.pending))
}

func (sim *simulation) finish() {
	for podIndex := range sim.trace.pods {
		state := sim.pods[podIndex]
		podTrace := sim.trace.pods[podIndex]
		deadlineMet := state.status == podCompleted && state.completionTick <= podTrace.deadlineTick
		if !deadlineMet {
			sim.result.DeadlineMisses++
		}
	}
	if ticks > 0 {
		sim.result.UtilizationPercent = sim.utilizationSum / float64(ticks)
	}
	sim.result.DuplicateDeviceOrPrematureReleaseViolations =
		sim.result.DuplicateDeviceViolations + sim.result.PrematureReleaseViolations
}

func evidenceCompleteTick(terminationTick int) int {
	completeAt := terminationTick + podGoneEvidenceDelayTicks
	if unprepareAt := terminationTick + unprepareEvidenceDelayTicks; unprepareAt > completeAt {
		completeAt = unprepareAt
	}
	return completeAt
}

func millis(tick int) int64 {
	return int64(tick+1) * logicalClockStepMillis
}

func evaluateHypotheses(rows []rawRow) []hypothesisVerdict {
	gateZeroFailures := true
	gateZeroUnsafe := true
	gateZeroRecovery := true
	contractZeroViolations := true
	nonContractViolations := map[string]int{
		"declared_only":   0,
		"posthoc_reclaim": 0,
		"gate":            0,
	}
	for _, row := range rows {
		if row.Arm == "gate" || row.Arm == "gate_contract" {
			if row.StartupFailures != 0 {
				gateZeroFailures = false
			}
			if row.UnsafeOccupancyCardTicks != 0 {
				gateZeroUnsafe = false
			}
			if row.RecoveryEvents != 0 {
				gateZeroRecovery = false
			}
		}
		if row.Arm == "gate_contract" && row.DuplicateDeviceOrPrematureReleaseViolations != 0 {
			contractZeroViolations = false
		}
		if _, ok := nonContractViolations[row.Arm]; ok {
			nonContractViolations[row.Arm] += row.DuplicateDeviceOrPrematureReleaseViolations
		}
	}

	heavyDeclaredFailures := totalStartupFailures(rows, "heavy", "declared_only")
	heavyPosthocFailures := totalStartupFailures(rows, "heavy", "posthoc_reclaim")
	h1 := gateZeroFailures && heavyDeclaredFailures > 0 && heavyPosthocFailures > 0

	h2Direction := true
	for _, loadName := range []string{"light", "medium", "heavy"} {
		posthocMean := meanUnsafeOccupancy(rows, loadName, "posthoc_reclaim")
		declaredMean := meanUnsafeOccupancy(rows, loadName, "declared_only")
		if loadName == "heavy" {
			if !(posthocMean < declaredMean) {
				h2Direction = false
			}
		} else if !(posthocMean <= declaredMean) {
			h2Direction = false
		}
	}
	h2 := gateZeroUnsafe && h2Direction

	heavyRecoveryEvents := totalInteger(rows, "heavy", "posthoc_reclaim", func(row rawRow) int { return row.RecoveryEvents })
	heavyRecoveryLatency := totalInteger(rows, "heavy", "posthoc_reclaim", func(row rawRow) int { return row.RecoveryLatencyTicks })
	h3 := heavyRecoveryEvents > 0 && heavyRecoveryLatency > 0 && gateZeroRecovery

	nonContractPositive := nonContractViolations["declared_only"] > 0 &&
		nonContractViolations["posthoc_reclaim"] > 0 &&
		nonContractViolations["gate"] > 0
	h4 := contractZeroViolations && nonContractPositive

	heavyWaitingGate := meanWaitingPodTicks(rows, "heavy", "gate")
	heavyWaitingContract := meanWaitingPodTicks(rows, "heavy", "gate_contract")
	heavyWaitingPosthoc := meanWaitingPodTicks(rows, "heavy", "posthoc_reclaim")
	heavyUtilizationContract := meanUtilization(rows, "heavy", "gate_contract")
	heavyUtilizationDeclared := meanUtilization(rows, "heavy", "declared_only")
	h5 := heavyWaitingGate > heavyWaitingPosthoc &&
		heavyWaitingContract > heavyWaitingPosthoc &&
		heavyUtilizationContract < heavyUtilizationDeclared

	return []hypothesisVerdict{
		{Name: "H1", Supported: h1},
		{Name: "H2", Supported: h2},
		{Name: "H3", Supported: h3},
		{Name: "H4", Supported: h4},
		{Name: "H5", Supported: h5},
	}
}

func rowsFor(rows []rawRow, loadName, arm string) []rawRow {
	selected := make([]rawRow, 0, len(seedList))
	for _, row := range rows {
		if row.Load == loadName && row.Arm == arm {
			selected = append(selected, row)
		}
	}
	return selected
}

func totalStartupFailures(rows []rawRow, loadName, arm string) int {
	return totalInteger(rows, loadName, arm, func(row rawRow) int { return row.StartupFailures })
}

func totalInteger(rows []rawRow, loadName, arm string, value func(rawRow) int) int {
	total := 0
	for _, row := range rowsFor(rows, loadName, arm) {
		total += value(row)
	}
	return total
}

func meanUnsafeOccupancy(rows []rawRow, loadName, arm string) float64 {
	selected := rowsFor(rows, loadName, arm)
	if len(selected) == 0 {
		return 0
	}
	total := 0
	for _, row := range selected {
		total += row.UnsafeOccupancyCardTicks
	}
	return float64(total) / float64(len(selected))
}

func meanWaitingPodTicks(rows []rawRow, loadName, arm string) float64 {
	selected := rowsFor(rows, loadName, arm)
	if len(selected) == 0 {
		return 0
	}
	total := int64(0)
	for _, row := range selected {
		total += row.WaitingPodTicks
	}
	return float64(total) / float64(len(selected))
}

func meanUtilization(rows []rawRow, loadName, arm string) float64 {
	selected := rowsFor(rows, loadName, arm)
	if len(selected) == 0 {
		return 0
	}
	total := 0.0
	for _, row := range selected {
		total += row.UtilizationPercent
	}
	return total / float64(len(selected))
}

func writeCSV(path string, rows []rawRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(csvHeader); err != nil {
		return err
	}
	for _, row := range rows {
		record := []string{
			row.Load,
			strconv.FormatInt(row.Seed, 10),
			row.Arm,
			strconv.Itoa(row.Started),
			strconv.Itoa(row.StartupFailures),
			strconv.Itoa(row.UnsafeOccupancyCardTicks),
			strconv.Itoa(row.RecoveryEvents),
			strconv.Itoa(row.RecoveryLatencyTicks),
			strconv.FormatInt(row.CapacityReturnedMiB, 10),
			formatFloat(row.UtilizationPercent),
			strconv.Itoa(row.Completed),
			strconv.Itoa(row.DeadlineMisses),
			strconv.FormatInt(row.WaitingPodTicks, 10),
			strconv.Itoa(row.DuplicateDeviceViolations),
			strconv.Itoa(row.PrematureReleaseViolations),
			strconv.Itoa(row.DuplicateDeviceOrPrematureReleaseViolations),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}
