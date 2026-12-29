// Command integrated-stress runs the pre-registered integrated stress
// experiment. It combines heterogeneous cards, hidden memory and slice
// occupancy, correlated bounded telemetry noise, stale/future/missing/flagged
// samples, reservation hold windows, terminal evidence delays, and
// deadline-bearing pods across six arms. The oracle tracks true occupancy,
// sample freshness, and terminal evidence independently of the tested policy.
// It writes one deterministic CSV and does not run upstream schedulers, a real
// GPU, or a cluster.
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
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	ticks                   = 60
	arrivalTicks            = 20
	logicalClockStepMillis  = int64(1_000)
	futureOffsetMillis      = int64(60_000)
	faultModulus            = 17
	faultFutureSlot         = 0
	faultMissingSlot        = 4
	faultFlaggedSlot        = 9
	faultExpiredSlot        = 13
	sensitiveEvery          = 10
	defaultOutputPath       = "experiments/integrated-stress/data/integrated-stress.csv"
	scoreWeightInterference = 1.0
	scoreWeightGap          = 1.0
	scoreWeightPacking      = 0.5
)

var podSizesMiB = []int64{256, 512, 1_024, 1_536}

var tenantPlan = []string{"a", "a", "a", "a", "a", "b", "b", "b", "c", "c"}

var seedList = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

type cardSpec struct {
	name      string
	memoryMiB int64
	slices    int
}

var cardCatalog = []cardSpec{
	{name: "small", memoryMiB: 2_048, slices: 4},
	{name: "medium", memoryMiB: 4_096, slices: 8},
	{name: "large", memoryMiB: 6_144, slices: 6},
}

type loadLevel struct {
	name      string
	cardCount int
	podCount  int
}

var loadLevels = []loadLevel{
	{name: "light", cardCount: 9, podCount: 90},
	{name: "medium", cardCount: 6, podCount: 120},
	{name: "tight", cardCount: 4, podCount: 160},
}

type stressProfile struct {
	name                           string
	refreshTicks                   int
	maxAgeMillis                   int64
	marginMiB                      int64
	noiseSigmaMiB                  int
	noiseBiasMiB                   int64
	noiseRho                       float64
	noiseRhoPermille               int
	noiseBoundMiB                  int64
	hiddenMemoryMaxMiB             int64
	hiddenMemoryStepMiB            int64
	hiddenSliceMax                 int
	holdBeforeTicks                int
	podGoneEvidenceDelayTicks      int
	unprepareEvidenceDelayTicks    int
	expectedWorstCaseErrorBoundMiB int64
}

var stressProfiles = []stressProfile{
	{
		name: "moderate", refreshTicks: 2, maxAgeMillis: 3_000, marginMiB: 256,
		noiseSigmaMiB: 32, noiseBiasMiB: 16, noiseRho: 0.5, noiseRhoPermille: 500,
		noiseBoundMiB: 112, hiddenMemoryMaxMiB: 256, hiddenMemoryStepMiB: 32, hiddenSliceMax: 1,
		holdBeforeTicks: 2, podGoneEvidenceDelayTicks: 1, unprepareEvidenceDelayTicks: 2,
		expectedWorstCaseErrorBoundMiB: 3*32 + (3*32 + 16),
	},
	{
		name: "harsh", refreshTicks: 3, maxAgeMillis: 3_000, marginMiB: 512,
		noiseSigmaMiB: 64, noiseBiasMiB: 32, noiseRho: 0.8, noiseRhoPermille: 800,
		noiseBoundMiB: 224, hiddenMemoryMaxMiB: 512, hiddenMemoryStepMiB: 64, hiddenSliceMax: 2,
		holdBeforeTicks: 3, podGoneEvidenceDelayTicks: 2, unprepareEvidenceDelayTicks: 4,
		expectedWorstCaseErrorBoundMiB: 3*64 + (3*64 + 32),
	},
}

type armSpec struct {
	name          string
	useGate       bool
	contract      bool
	respectHold   bool
	strictHardEnd bool
	queueEDF      bool
}

var armSpecs = []armSpec{
	{name: "declared_only"},
	{name: "gate", useGate: true},
	{name: "gate_contract", useGate: true, contract: true},
	{name: "gate_hold_safe", useGate: true, respectHold: true},
	{name: "gate_queue", useGate: true, queueEDF: true},
	{name: "gate_contract_hold_safe_queue", useGate: true, contract: true, respectHold: true, strictHardEnd: true, queueEDF: true},
}

type tracePod struct {
	pod           model.Pod
	arrivalTick   int
	durationTicks int
	deadlineTick  int
	earliestTick  int
}

type cardTrace struct {
	id           string
	node         string
	memoryMiB    int64
	sliceCount   int
	hiddenMemory []int64
	hiddenSlices []int
}

type trace struct {
	load        loadLevel
	profile     stressProfile
	seed        int64
	cards       []cardTrace
	pods        []tracePod
	noiseByCard [][]int64
}

type slotState struct {
	occupied             bool
	evidenceCompleteTick int
}

type cardRuntime struct {
	trace              cardTrace
	activeMemoryMiB    int64
	activeSlices       int
	sampleFreeRaw      int64
	sampleActiveMemory int64
	sampleAtMillis     int64
	sampleFlagged      bool
	slots              []slotState
}

type podStatus int

const (
	podPending podStatus = iota
	podPlanned
	podActive
	podCompleted
	podRejected
)

type podRuntime struct {
	status         podStatus
	bookingIndex   int
	cardIndex      int
	activationTick int
	completionTick int
	endTick        int
	leaseID        string
	slotIndexes    []int
}

type bookingState int

const (
	bookingPlanned bookingState = iota
	bookingActive
	bookingCompleted
	bookingCancelled
)

type booking struct {
	id            string
	podIndex      int
	cardIndex     int
	placement     model.Placement
	holdStartTick int
	startTick     int
	endTick       int
	slices        int
	memoryMiB     int64
	state         bookingState
	leaseID       string
	intervalIndex int
}

type occupancyInterval struct {
	id        string
	cardIndex int
	startTick int
	endTick   int
	slices    int
	memoryMiB int64
	active    bool
}

type pendingRelease struct {
	podIndex               int
	cardIndex              int
	leaseID                string
	memoryMiB              int64
	slices                 int
	slotIndexes            []int
	podGoneDue             int
	unprepareDue           int
	observedPodGone        bool
	observedDeviceReleased bool
}

type rawRow struct {
	Load                        string
	StressProfile               string
	Seed                        int64
	Arm                         string
	Cards                       int
	Pods                        int
	Ticks                       int
	NoiseSigmaMiB               int
	NoiseBiasMiB                int64
	NoiseRhoPermille            int
	NoiseBoundMiB               int64
	MarginMiB                   int64
	MaxAgeMillis                int64
	RefreshTicks                int
	HoldBeforeTicks             int
	PodGoneEvidenceDelayTicks   int
	UnprepareEvidenceDelayTicks int
	HiddenMemoryMaxMiB          int64
	HiddenMemoryStepMiB         int64
	HiddenSliceMax              int
	Attempts                    int
	PlannedBookings             int
	PlanningRejects             int
	Started                     int
	Completed                   int
	DeadlineMisses              int
	DeadlineRejections          int
	UnsafeMemoryAccepts         int
	UnsafeSliceAccepts          int
	StaleAccepts                int
	FutureAccepts               int
	MissingAccepts              int
	FlaggedAccepts              int
	ExpiredAccepts              int
	MarginBandAccepts           int
	PrestartHoldConflicts       int
	PrematureReleaseViolations  int
	DuplicateRebindViolations   int
	ActivationGateRejects       int
	BindFailures                int
	UnsafeMemoryCardTicks       int
	UnsafeSliceCardTicks        int
	WaitingPodTicks             int64
	WaitP50Ticks                float64
	WaitP95Ticks                float64
	UtilizationPercent          float64
	IdleGapMiBticks             int64
	PrestartHoldMiBticks        int64
	EvidenceHeldMiBticks        int64
	CapacityHeldMiBticks        int64
	OracleInvariantViolations   int
}

type hypothesisVerdict struct {
	Name      string
	Supported bool
}

var csvHeader = []string{
	"load", "stress_profile", "seed", "arm", "cards", "pods", "ticks",
	"noise_sigma_mib", "noise_bias_mib", "noise_rho_permille", "noise_bound_mib",
	"margin_mib", "max_age_millis", "refresh_ticks", "hold_before_ticks",
	"pod_gone_evidence_delay_ticks", "unprepare_evidence_delay_ticks",
	"hidden_memory_max_mib", "hidden_memory_step_mib", "hidden_slice_max",
	"attempts", "planned_bookings", "planning_rejects", "started", "completed",
	"deadline_misses", "deadline_rejections", "unsafe_memory_accepts",
	"unsafe_slice_accepts", "stale_accepts", "future_accepts", "missing_accepts",
	"flagged_accepts", "expired_accepts", "margin_band_accepts",
	"prestart_hold_conflicts", "premature_release_violations",
	"duplicate_rebind_violations", "activation_gate_rejects", "bind_failures",
	"unsafe_memory_card_ticks", "unsafe_slice_card_ticks", "waiting_pod_ticks",
	"wait_p50_ticks", "wait_p95_ticks", "utilization_pct", "idle_gap_mib_ticks",
	"prestart_hold_mib_ticks", "evidence_held_mib_ticks",
	"capacity_held_mib_ticks", "oracle_invariant_violations",
}

type sampleClass int

const (
	sampleFresh sampleClass = iota
	sampleFuture
	sampleMissing
	sampleFlagged
	sampleExpired
)

type simulation struct {
	trace            trace
	arm              armSpec
	profile          stressProfile
	cards            []cardRuntime
	pods             []podRuntime
	bookings         []booking
	intervals        []occupancyInterval
	pending          []int
	nextArrival      int
	leases           *lease.Manager
	exec             *execute.Executor
	pendingReleases  []pendingRelease
	waitTicks        []int
	utilizationSum   float64
	result           rawRow
	cardIndexByIDMap map[string]int
}

func main() {
	outPath := flag.String("out", defaultOutputPath, "CSV output path")
	flag.Parse()

	rows := runGrid()
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, "integrated-stress:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func runGrid() []rawRow {
	rows := make([]rawRow, 0, len(loadLevels)*len(stressProfiles)*len(seedList)*len(armSpecs))
	for _, load := range loadLevels {
		for _, profile := range stressProfiles {
			for _, seed := range seedList {
				generated := buildTrace(load, profile, seed)
				for _, arm := range armSpecs {
					rows = append(rows, runArm(generated, arm))
				}
			}
		}
	}
	return rows
}

func tickMillis(tick int) int64 {
	return int64(tick+1) * logicalClockStepMillis
}

func tickFromMillis(value int64) (int, bool) {
	if value < logicalClockStepMillis || value%logicalClockStepMillis != 0 {
		return 0, false
	}
	return int(value/logicalClockStepMillis) - 1, true
}

func seedHash(parts ...string) int64 {
	hasher := fnv.New64a()
	for index, part := range parts {
		if index > 0 {
			_, _ = hasher.Write([]byte("/"))
		}
		_, _ = hasher.Write([]byte(part))
	}
	return int64(hasher.Sum64())
}

func buildTrace(load loadLevel, profile stressProfile, seed int64) trace {
	cards := make([]cardTrace, load.cardCount)
	for cardIndex := range cards {
		spec := cardCatalog[cardIndex%len(cardCatalog)]
		cards[cardIndex] = cardTrace{
			id:           fmt.Sprintf("card-%02d", cardIndex),
			node:         fmt.Sprintf("node-%d", cardIndex/4),
			memoryMiB:    spec.memoryMiB,
			sliceCount:   spec.slices,
			hiddenMemory: make([]int64, ticks),
			hiddenSlices: make([]int, ticks),
		}
	}

	// Pod trace depends only on load and seed, so moderate and harsh use the
	// same offered workload for a paired comparison.
	podRng := rand.New(rand.NewSource(seedHash("integrated-stress", "pod", load.name, strconv.FormatInt(seed, 10))))
	pods := make([]tracePod, load.podCount)
	for index := range pods {
		size := podSizesMiB[podRng.Intn(len(podSizesMiB))]
		slices := 1 + podRng.Intn(2)
		duration := 2 + podRng.Intn(7)
		deadlineOffset := 10 + podRng.Intn(7)
		if podRng.Intn(2) == 0 {
			deadlineOffset = 20 + podRng.Intn(11)
		}
		leadTicks := 0
		if index%4 == 0 {
			leadTicks = 2 + podRng.Intn(5)
		}
		arrival := index * arrivalTicks / load.podCount
		deadline := arrival + deadlineOffset
		earliest := arrival + leadTicks
		pods[index] = tracePod{
			pod: model.Pod{
				ID:             fmt.Sprintf("pod-%04d", index),
				PodUID:         fmt.Sprintf("pod-uid-%04d", index),
				Slices:         slices,
				MemoryMiB:      size,
				DurationMillis: int64(duration) * logicalClockStepMillis,
				SubmitMillis:   tickMillis(arrival),
				DeadlineMillis: tickMillis(deadline),
				Priority:       0,
				Tenant:         tenantPlan[index%len(tenantPlan)],
				Sensitive:      index%sensitiveEvery == 0,
			},
			arrivalTick:   arrival,
			durationTicks: duration,
			deadlineTick:  deadline,
			earliestTick:  earliest,
		}
	}

	hiddenRng := rand.New(rand.NewSource(seedHash("integrated-stress", "hidden", load.name, profile.name, strconv.FormatInt(seed, 10))))
	maxMemoryUnits := int(profile.hiddenMemoryMaxMiB / profile.hiddenMemoryStepMiB)
	for cardIndex := range cards {
		memoryState := hiddenRng.Intn(maxMemoryUnits + 1)
		sliceState := hiddenRng.Intn(profile.hiddenSliceMax + 1)
		for tick := 0; tick < ticks; tick++ {
			if tick > 0 {
				memoryState = clampInt(memoryState+hiddenRng.Intn(3)-1, 0, maxMemoryUnits)
				sliceState = clampInt(sliceState+hiddenRng.Intn(3)-1, 0, profile.hiddenSliceMax)
			}
			cards[cardIndex].hiddenMemory[tick] = int64(memoryState) * profile.hiddenMemoryStepMiB
			cards[cardIndex].hiddenSlices[tick] = sliceState
		}
	}

	noiseByCard := make([][]int64, load.cardCount)
	for cardIndex := range noiseByCard {
		noiseByCard[cardIndex] = make([]int64, ticks)
	}
	noiseRng := rand.New(rand.NewSource(seedHash("integrated-stress", "noise", load.name, profile.name, strconv.FormatInt(seed, 10))))
	noiseState := make([]float64, load.cardCount)
	for tick := 0; tick < ticks; tick++ {
		if tick%profile.refreshTicks != 0 {
			continue
		}
		for cardIndex := range cards {
			z := noiseRng.NormFloat64()
			z = clampFloat(z, -3, 3)
			raw := profile.noiseRho*noiseState[cardIndex] + (1-profile.noiseRho)*float64(profile.noiseBiasMiB) +
				float64(profile.noiseSigmaMiB)*z
			bound := float64(profile.noiseBoundMiB)
			raw = clampFloat(raw, -bound, bound)
			noiseState[cardIndex] = raw
			rounded := int64(math.Round(raw))
			if rounded > profile.noiseBoundMiB {
				rounded = profile.noiseBoundMiB
			}
			if rounded < -profile.noiseBoundMiB {
				rounded = -profile.noiseBoundMiB
			}
			noiseByCard[cardIndex][tick] = rounded
		}
	}

	return trace{
		load:        load,
		profile:     profile,
		seed:        seed,
		cards:       cards,
		pods:        pods,
		noiseByCard: noiseByCard,
	}
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func clampFloat(value, low, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func clampInt64(value, low, high int64) int64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func newSimulation(generated trace, arm armSpec) *simulation {
	cards := make([]cardRuntime, len(generated.cards))
	for cardIndex := range cards {
		cards[cardIndex] = cardRuntime{
			trace:          generated.cards[cardIndex],
			sampleFreeRaw:  generated.cards[cardIndex].memoryMiB,
			sampleAtMillis: 0,
			sampleFlagged:  false,
			slots:          make([]slotState, generated.cards[cardIndex].sliceCount),
		}
	}
	pods := make([]podRuntime, len(generated.pods))
	for podIndex := range pods {
		pods[podIndex] = podRuntime{
			status:         podPending,
			bookingIndex:   -1,
			cardIndex:      -1,
			activationTick: -1,
			completionTick: -1,
			endTick:        -1,
		}
	}
	leases := lease.New()
	if arm.contract {
		leases.SetRequireTerminalEvidence(true)
	}
	exec := &execute.Executor{
		Directory:               directory.New(initialDirectoryCards(generated)),
		Leases:                  leases,
		RequireTerminalEvidence: arm.contract,
	}
	profile := generated.profile
	result := rawRow{
		Load:                        generated.load.name,
		StressProfile:               profile.name,
		Seed:                        generated.seed,
		Arm:                         arm.name,
		Cards:                       generated.load.cardCount,
		Pods:                        generated.load.podCount,
		Ticks:                       ticks,
		NoiseSigmaMiB:               profile.noiseSigmaMiB,
		NoiseBiasMiB:                profile.noiseBiasMiB,
		NoiseRhoPermille:            profile.noiseRhoPermille,
		NoiseBoundMiB:               profile.noiseBoundMiB,
		MarginMiB:                   profile.marginMiB,
		MaxAgeMillis:                profile.maxAgeMillis,
		RefreshTicks:                profile.refreshTicks,
		HoldBeforeTicks:             profile.holdBeforeTicks,
		PodGoneEvidenceDelayTicks:   profile.podGoneEvidenceDelayTicks,
		UnprepareEvidenceDelayTicks: profile.unprepareEvidenceDelayTicks,
		HiddenMemoryMaxMiB:          profile.hiddenMemoryMaxMiB,
		HiddenMemoryStepMiB:         profile.hiddenMemoryStepMiB,
		HiddenSliceMax:              profile.hiddenSliceMax,
		WaitP50Ticks:                math.NaN(),
		WaitP95Ticks:                math.NaN(),
	}
	if !arm.useGate {
		result.MarginMiB = 0
		result.MaxAgeMillis = 0
	}
	cardIndexByID := make(map[string]int, len(cards))
	for cardIndex := range cards {
		cardIndexByID[cards[cardIndex].trace.id] = cardIndex
	}
	return &simulation{
		trace:            generated,
		arm:              arm,
		profile:          profile,
		cards:            cards,
		pods:             pods,
		leases:           leases,
		exec:             exec,
		result:           result,
		cardIndexByIDMap: cardIndexByID,
	}
}

func initialDirectoryCards(generated trace) []model.Card {
	cards := make([]model.Card, len(generated.cards))
	for cardIndex, card := range generated.cards {
		cards[cardIndex] = model.Card{
			ID:                      card.id,
			Node:                    card.node,
			Form:                    model.FormTimeSlice,
			SliceCount:              card.sliceCount,
			MemoryMiB:               card.memoryMiB,
			DeclaredFreeMiB:         card.memoryMiB,
			MeasuredFreeMiB:         card.memoryMiB,
			MeasuredUsedMiB:         0,
			MeasuredAtMillis:        tickMillis(0),
			DeclaredSampledAtMillis: 0,
		}
	}
	return cards
}

func runArm(generated trace, arm armSpec) rawRow {
	sim := newSimulation(generated, arm)
	for tick := 0; tick < ticks; tick++ {
		sim.refreshTelemetry(tick)
		sim.rebuildDirectory(tick)
		sim.processCompletionsAndEvidence(tick)
		sim.addArrivals(tick)
		sim.planPending(tick)
		sim.activateDue(tick)
		sim.rejectDeadlines(tick)
		sim.sampleTick(tick)
	}
	sim.finish()
	return sim.result
}

func (sim *simulation) refreshTelemetry(tick int) {
	if tick%sim.profile.refreshTicks != 0 {
		return
	}
	refreshIndex := tick / sim.profile.refreshTicks
	now := tickMillis(tick)
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		noise := sim.trace.noiseByCard[cardIndex][tick]
		faultSlot := (3*refreshIndex + 5*cardIndex) % faultModulus
		switch faultSlot {
		case faultFutureSlot:
			sim.applySample(cardIndex, tick, noise)
			card.sampleAtMillis = now + futureOffsetMillis
			card.sampleFlagged = false
		case faultMissingSlot:
			card.sampleAtMillis = 0
			card.sampleFlagged = false
		case faultFlaggedSlot:
			sim.applySample(cardIndex, tick, noise)
			card.sampleAtMillis = now
			card.sampleFlagged = true
		case faultExpiredSlot:
			sim.applySample(cardIndex, tick, noise)
			card.sampleAtMillis = now - sim.profile.maxAgeMillis - logicalClockStepMillis
			card.sampleFlagged = false
		default:
			sim.applySample(cardIndex, tick, noise)
			card.sampleAtMillis = now
			card.sampleFlagged = false
		}
	}
}

func (sim *simulation) applySample(cardIndex, tick int, noise int64) {
	card := &sim.cards[cardIndex]
	activeMemory := card.activeMemoryMiB
	card.sampleActiveMemory = activeMemory
	trueFree := card.trace.memoryMiB - activeMemory - card.trace.hiddenMemory[tick]
	card.sampleFreeRaw = clampInt64(trueFree+noise, 0, card.trace.memoryMiB)
}

func (sim *simulation) liveTotals() []struct {
	memoryMiB int64
	slices    int
} {
	totals := make([]struct {
		memoryMiB int64
		slices    int
	}, len(sim.cards))
	for _, l := range sim.leases.List() {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		cardIndex, ok := sim.cardIndexByIDMap[l.Placement.CardID]
		if !ok {
			continue
		}
		totals[cardIndex].memoryMiB += l.MemoryMiB
		totals[cardIndex].slices += l.Slices
	}
	return totals
}

func (sim *simulation) decisionCardView(cardIndex int, tick int, committedMemoryMiB int64, committedSlices int) model.Card {
	card := &sim.cards[cardIndex]
	total := card.trace.memoryMiB
	declaredFree := clampInt64(total-committedMemoryMiB, 0, total)
	var measuredFree int64
	var measuredAtMillis int64
	var stale bool
	if !sim.arm.useGate {
		measuredFree = declaredFree
		measuredAtMillis = tickMillis(tick)
		stale = false
	} else {
		raw := card.sampleFreeRaw
		delta := committedMemoryMiB - card.sampleActiveMemory
		availableCap := clampInt64(total-committedMemoryMiB, 0, total)
		measuredFree = clampInt64(raw-delta, 0, availableCap)
		measuredAtMillis = card.sampleAtMillis
		stale = card.sampleFlagged
	}
	return model.Card{
		ID:                      card.trace.id,
		Node:                    card.trace.node,
		Form:                    model.FormTimeSlice,
		SliceCount:              card.trace.sliceCount,
		UsedSlices:              committedSlices,
		MemoryMiB:               total,
		DeclaredFreeMiB:         declaredFree,
		MeasuredFreeMiB:         measuredFree,
		MeasuredUsedMiB:         total - measuredFree,
		MeasuredAtMillis:        measuredAtMillis,
		DeclaredSampledAtMillis: 0,
		Stale:                   stale,
	}
}

func (sim *simulation) rebuildDirectory(tick int) {
	totals := sim.liveTotals()
	cards := make([]model.Card, len(sim.cards))
	for cardIndex := range sim.cards {
		cards[cardIndex] = sim.decisionCardView(cardIndex, tick, totals[cardIndex].memoryMiB, totals[cardIndex].slices)
	}
	sim.exec.Directory = directory.New(cards)
}

func (sim *simulation) processCompletionsAndEvidence(tick int) {
	now := tickMillis(tick)
	remainingReleases := make([]pendingRelease, 0, len(sim.pendingReleases))
	for _, release := range sim.pendingReleases {
		if tick >= release.podGoneDue {
			release.observedPodGone = true
		}
		if tick >= release.unprepareDue {
			release.observedDeviceReleased = true
		}
		if release.observedPodGone && release.observedDeviceReleased {
			evidence := lease.TerminalEvidence{
				PodGone:                true,
				DeviceReleased:         true,
				ObservedAtMillis:       now,
				PodGoneAtMillis:        now,
				DeviceReleasedAtMillis: now,
			}
			ok, err := sim.exec.CompleteWithEvidence(release.leaseID, now, evidence)
			if err != nil || !ok {
				sim.result.OracleInvariantViolations++
			}
			card := &sim.cards[release.cardIndex]
			for _, slotIndex := range release.slotIndexes {
				slot := &card.slots[slotIndex]
				slot.occupied = false
				slot.evidenceCompleteTick = tick
			}
			continue
		}
		remainingReleases = append(remainingReleases, release)
	}
	sim.pendingReleases = remainingReleases

	maxDelay := maxInt(sim.profile.podGoneEvidenceDelayTicks, sim.profile.unprepareEvidenceDelayTicks)
	for podIndex := range sim.pods {
		pod := &sim.pods[podIndex]
		if pod.status != podActive || pod.endTick > tick {
			continue
		}
		tracePod := &sim.trace.pods[podIndex]
		card := &sim.cards[pod.cardIndex]
		card.activeMemoryMiB -= tracePod.pod.MemoryMiB
		card.activeSlices -= tracePod.pod.Slices
		pod.status = podCompleted
		pod.completionTick = tick
		if pod.bookingIndex >= 0 {
			sim.bookings[pod.bookingIndex].state = bookingCompleted
		}
		sim.result.Completed++
		evidenceComplete := tick + maxDelay
		if sim.arm.contract {
			sim.pendingReleases = append(sim.pendingReleases, pendingRelease{
				podIndex:     podIndex,
				cardIndex:    pod.cardIndex,
				leaseID:      pod.leaseID,
				memoryMiB:    tracePod.pod.MemoryMiB,
				slices:       tracePod.pod.Slices,
				slotIndexes:  append([]int(nil), pod.slotIndexes...),
				podGoneDue:   tick + sim.profile.podGoneEvidenceDelayTicks,
				unprepareDue: tick + sim.profile.unprepareEvidenceDelayTicks,
			})
			continue
		}
		for _, slotIndex := range pod.slotIndexes {
			slot := &card.slots[slotIndex]
			slot.occupied = false
			slot.evidenceCompleteTick = evidenceComplete
		}
		if tick < evidenceComplete {
			sim.result.PrematureReleaseViolations++
		}
		if !sim.exec.Complete(pod.leaseID, now) {
			sim.result.OracleInvariantViolations++
		}
	}
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func (sim *simulation) addArrivals(tick int) {
	for sim.nextArrival < len(sim.trace.pods) && sim.trace.pods[sim.nextArrival].arrivalTick <= tick {
		sim.pending = append(sim.pending, sim.nextArrival)
		sim.nextArrival++
	}
}

func (sim *simulation) planningLeases() []model.Lease {
	live := sim.leases.List()
	out := make([]model.Lease, 0, len(live))
	for _, l := range live {
		if l.State != model.LeaseActive && l.State != model.LeasePending {
			continue
		}
		copied := l
		if copied.State == model.LeaseActive && copied.DurationMillis > 0 && copied.StartMillis > 0 {
			copied.HardEndMillis = copied.StartMillis + copied.DurationMillis
		}
		out = append(out, copied)
	}
	return out
}

func (sim *simulation) plannerInventory(tick int, planningLeases []model.Lease) []model.Card {
	totals := sim.liveTotals()
	inventory := make([]model.Card, len(sim.cards))
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		total := card.trace.memoryMiB
		if !sim.arm.useGate {
			inventory[cardIndex] = model.Card{
				ID:                      card.trace.id,
				Node:                    card.trace.node,
				Form:                    model.FormTimeSlice,
				SliceCount:              card.trace.sliceCount,
				UsedSlices:              0,
				MemoryMiB:               total,
				DeclaredFreeMiB:         total,
				MeasuredFreeMiB:         total,
				MeasuredUsedMiB:         0,
				MeasuredAtMillis:        tickMillis(tick),
				DeclaredSampledAtMillis: 0,
			}
			continue
		}
		committedMemory := totals[cardIndex].memoryMiB
		delta := committedMemory - card.sampleActiveMemory
		availableCap := clampInt64(total-committedMemory, 0, total)
		measuredEffective := clampInt64(card.sampleFreeRaw-delta, 0, availableCap)
		var overlays int64
		for _, l := range planningLeases {
			if l.Placement.CardID != card.trace.id {
				continue
			}
			if l.State != model.LeaseActive && l.State != model.LeasePending {
				continue
			}
			if lease.OverlaysCardSnapshot(l, card.sampleAtMillis) {
				overlays += l.MemoryMiB
			}
		}
		if overlays > total {
			overlays = total
		}
		inputMeasured := clampInt64(measuredEffective+overlays, 0, total)
		inventory[cardIndex] = model.Card{
			ID:                      card.trace.id,
			Node:                    card.trace.node,
			Form:                    model.FormTimeSlice,
			SliceCount:              card.trace.sliceCount,
			UsedSlices:              0,
			MemoryMiB:               total,
			DeclaredFreeMiB:         total,
			MeasuredFreeMiB:         inputMeasured,
			MeasuredUsedMiB:         total - inputMeasured,
			MeasuredAtMillis:        card.sampleAtMillis,
			DeclaredSampledAtMillis: 0,
			Stale:                   card.sampleFlagged,
		}
	}
	return inventory
}

func (sim *simulation) planCommitments() []reservation.Commitment {
	commitments := make([]reservation.Commitment, 0)
	for index := range sim.bookings {
		b := &sim.bookings[index]
		if b.state != bookingPlanned {
			continue
		}
		commitments = append(commitments, reservation.Commitment{
			ID:          "booking:" + b.id,
			CardID:      b.placement.CardID,
			StartMillis: tickMillis(b.holdStartTick),
			EndMillis:   tickMillis(b.endTick),
			Slices:      b.slices,
			MemoryMiB:   b.memoryMiB,
		})
	}
	return commitments
}

func (sim *simulation) gateConfig(tick int) reconcile.Gate {
	if !sim.arm.useGate {
		return reconcile.Gate{Disabled: true, NowMillis: tickMillis(tick)}
	}
	return reconcile.Gate{
		MarginMiB:    sim.profile.marginMiB,
		MaxAgeMillis: sim.profile.maxAgeMillis,
		NowMillis:    tickMillis(tick),
	}
}

func (sim *simulation) orderPending(tick int) {
	sort.SliceStable(sim.pending, func(left, right int) bool {
		leftPod := &sim.trace.pods[sim.pending[left]]
		rightPod := &sim.trace.pods[sim.pending[right]]
		if sim.arm.queueEDF {
			leftDeadline := leftPod.deadlineTick
			rightDeadline := rightPod.deadlineTick
			if leftDeadline != rightDeadline {
				return leftDeadline < rightDeadline
			}
			leftLatestStart := leftDeadline - leftPod.durationTicks
			rightLatestStart := rightDeadline - rightPod.durationTicks
			if leftLatestStart != rightLatestStart {
				return leftLatestStart < rightLatestStart
			}
		}
		if leftPod.arrivalTick != rightPod.arrivalTick {
			return leftPod.arrivalTick < rightPod.arrivalTick
		}
		return sim.pending[left] < sim.pending[right]
	})
}

func (sim *simulation) planPending(tick int) {
	if len(sim.pending) == 0 {
		return
	}
	sim.orderPending(tick)
	remaining := make([]int, 0, len(sim.pending))
	planningLeases := sim.planningLeases()
	inventory := sim.plannerInventory(tick, planningLeases)
	commitments := sim.planCommitments()
	gate := sim.gateConfig(tick)
	checker := feasibility.Checker{}
	now := tickMillis(tick)
	horizonEnd := int64(ticks) * logicalClockStepMillis
	searchHorizon := horizonEnd - now
	for _, podIndex := range sim.pending {
		pod := &sim.pods[podIndex]
		if pod.status != podPending {
			continue
		}
		tracePod := &sim.trace.pods[podIndex]
		sim.result.Attempts++
		if searchHorizon <= 0 {
			sim.result.PlanningRejects++
			remaining = append(remaining, podIndex)
			continue
		}
		request := reservation.Request{
			ID:                  tracePod.pod.ID,
			Pod:                 tracePod.pod,
			EarliestStartMillis: tickMillis(tracePod.earliestTick),
			DurationMillis:      int64(tracePod.durationTicks) * logicalClockStepMillis,
		}
		bookings, errs := reservation.Plan([]reservation.Request{request}, reservation.Options{
			NowMillis:            now,
			HoldBeforeMillis:     int64(sim.profile.holdBeforeTicks) * logicalClockStepMillis,
			SearchHorizonMillis:  searchHorizon,
			Gate:                 gate,
			Checker:              checker,
			Scorer:               scoring.Scorer{Weights: scoring.Weights{Interference: scoreWeightInterference, Gap: scoreWeightGap, Packing: scoreWeightPacking}},
			Inventory:            inventory,
			Leases:               planningLeases,
			Commitments:          commitments,
			RespectHoldIntervals: sim.arm.respectHold,
			StrictHardEnd:        sim.arm.strictHardEnd,
		})
		if len(errs) > 0 || len(bookings) != 1 {
			sim.result.PlanningRejects++
			remaining = append(remaining, podIndex)
			continue
		}
		planned := bookings[0]
		startTick, startOK := tickFromMillis(planned.StartMillis)
		endTick, endOK := tickFromMillis(planned.EndMillis)
		holdStartTick, holdOK := tickFromMillis(planned.HoldStartMillis)
		cardIndex, cardOK := sim.cardIndexByIDMap[planned.Placement.CardID]
		if !startOK || !endOK || !holdOK || !cardOK ||
			startTick < tick || endTick <= startTick ||
			holdStartTick < tick || holdStartTick > startTick || endTick > ticks-1 {
			sim.result.OracleInvariantViolations++
			sim.result.PlanningRejects++
			remaining = append(remaining, podIndex)
			continue
		}
		if sim.prestartConflict(cardIndex, holdStartTick, startTick, tracePod.pod.Slices, tracePod.pod.MemoryMiB) {
			sim.result.PrestartHoldConflicts++
		}
		sim.result.PlannedBookings++
		newBooking := booking{
			id:            fmt.Sprintf("booking-%05d", len(sim.bookings)+1),
			podIndex:      podIndex,
			cardIndex:     cardIndex,
			placement:     planned.Placement,
			holdStartTick: holdStartTick,
			startTick:     startTick,
			endTick:       endTick,
			slices:        tracePod.pod.Slices,
			memoryMiB:     tracePod.pod.MemoryMiB,
			state:         bookingPlanned,
			intervalIndex: -1,
		}
		sim.bookings = append(sim.bookings, newBooking)
		bookingIndex := len(sim.bookings) - 1
		sim.bookings[bookingIndex].intervalIndex = sim.addOccupancyInterval(&sim.bookings[bookingIndex])
		pod.status = podPlanned
		pod.bookingIndex = bookingIndex
		commitments = append(commitments, reservation.Commitment{
			ID:          "booking:" + sim.bookings[bookingIndex].id,
			CardID:      planned.Placement.CardID,
			StartMillis: tickMillis(holdStartTick),
			EndMillis:   tickMillis(endTick),
			Slices:      tracePod.pod.Slices,
			MemoryMiB:   tracePod.pod.MemoryMiB,
		})
	}
	sim.pending = remaining
}

func (sim *simulation) prestartConflict(cardIndex, holdStartTick, startTick, slices int, memoryMiB int64) bool {
	if startTick <= holdStartTick {
		return false
	}
	capacity := sim.cards[cardIndex]
	for tick := holdStartTick; tick < startTick; tick++ {
		usedSlices := slices
		usedMemory := memoryMiB
		for intervalIndex := range sim.intervals {
			interval := &sim.intervals[intervalIndex]
			if !interval.active || interval.cardIndex != cardIndex {
				continue
			}
			if interval.startTick <= tick && tick < interval.endTick {
				usedSlices += interval.slices
				usedMemory += interval.memoryMiB
			}
		}
		if usedSlices > capacity.trace.sliceCount || usedMemory > capacity.trace.memoryMiB {
			return true
		}
	}
	return false
}

func (sim *simulation) addOccupancyInterval(b *booking) int {
	sim.intervals = append(sim.intervals, occupancyInterval{
		id:        b.id,
		cardIndex: b.cardIndex,
		startTick: b.holdStartTick,
		endTick:   b.endTick,
		slices:    b.slices,
		memoryMiB: b.memoryMiB,
		active:    true,
	})
	return len(sim.intervals) - 1
}

func (sim *simulation) cancelBooking(bookingIndex int) {
	if bookingIndex < 0 || bookingIndex >= len(sim.bookings) {
		return
	}
	b := &sim.bookings[bookingIndex]
	if b.state == bookingCancelled {
		return
	}
	b.state = bookingCancelled
	if b.intervalIndex >= 0 && b.intervalIndex < len(sim.intervals) {
		sim.intervals[b.intervalIndex].active = false
	}
	pod := &sim.pods[b.podIndex]
	if pod.bookingIndex == bookingIndex {
		pod.bookingIndex = -1
		if pod.status == podPlanned {
			pod.status = podPending
		}
	}
}

func (sim *simulation) activateDue(tick int) {
	due := make([]int, 0)
	for bookingIndex := range sim.bookings {
		b := &sim.bookings[bookingIndex]
		if b.state == bookingPlanned && b.startTick <= tick {
			due = append(due, bookingIndex)
		}
	}
	sort.SliceStable(due, func(left, right int) bool {
		leftBooking := &sim.bookings[due[left]]
		rightBooking := &sim.bookings[due[right]]
		if leftBooking.startTick != rightBooking.startTick {
			return leftBooking.startTick < rightBooking.startTick
		}
		return leftBooking.podIndex < rightBooking.podIndex
	})
	checker := feasibility.Checker{}
	for _, bookingIndex := range due {
		b := &sim.bookings[bookingIndex]
		pod := &sim.pods[b.podIndex]
		tracePod := &sim.trace.pods[b.podIndex]
		if pod.status != podPlanned {
			sim.result.OracleInvariantViolations++
			continue
		}
		if b.startTick != tick {
			sim.result.OracleInvariantViolations++
		}
		card := &sim.cards[b.cardIndex]
		if sim.arm.useGate {
			totals := sim.liveTotals()
			view := sim.decisionCardView(b.cardIndex, tick, totals[b.cardIndex].memoryMiB, totals[b.cardIndex].slices)
			gate := reconcile.Gate{
				MarginMiB:    sim.profile.marginMiB,
				MaxAgeMillis: sim.profile.maxAgeMillis,
				NowMillis:    tickMillis(tick),
			}
			if !gate.Check(tracePod.pod, view).Admit || !checker.Check(tracePod.pod, view).Admit {
				sim.result.ActivationGateRejects++
				sim.cancelBooking(bookingIndex)
				pod.status = podPending
				sim.pending = append(sim.pending, b.podIndex)
				continue
			}
		}
		leaseRecord := sim.exec.Bind(tracePod.pod, b.placement, tickMillis(tick))
		if leaseRecord.ID == "" {
			sim.result.BindFailures++
			sim.cancelBooking(bookingIndex)
			pod.status = podPending
			sim.pending = append(sim.pending, b.podIndex)
			continue
		}
		b.state = bookingActive
		b.leaseID = leaseRecord.ID
		pod.status = podActive
		pod.cardIndex = b.cardIndex
		pod.activationTick = tick
		pod.completionTick = -1
		pod.endTick = b.endTick
		pod.leaseID = leaseRecord.ID
		pod.bookingIndex = bookingIndex
		sim.recordAccept(tick, b.cardIndex, tracePod.pod)
		slotIndexes, duplicateViolation := allocateSlots(card, tracePod.pod.Slices, tick)
		if duplicateViolation {
			sim.result.DuplicateRebindViolations++
		}
		pod.slotIndexes = slotIndexes
		card.activeMemoryMiB += tracePod.pod.MemoryMiB
		card.activeSlices += tracePod.pod.Slices
		sim.result.Started++
		sim.waitTicks = append(sim.waitTicks, tick-tracePod.arrivalTick)
	}
}

func allocateSlots(card *cardRuntime, slices, tick int) ([]int, bool) {
	chosen := make([]int, 0, slices)
	for slotIndex := range card.slots {
		if card.slots[slotIndex].occupied {
			continue
		}
		chosen = append(chosen, slotIndex)
		if len(chosen) == slices {
			break
		}
	}
	if len(chosen) < slices {
		return chosen, false
	}
	duplicate := false
	for _, slotIndex := range chosen {
		if card.slots[slotIndex].evidenceCompleteTick > tick {
			duplicate = true
			break
		}
	}
	for _, slotIndex := range chosen {
		card.slots[slotIndex].occupied = true
		card.slots[slotIndex].evidenceCompleteTick = 0
	}
	return chosen, duplicate
}

func (sim *simulation) recordAccept(tick, cardIndex int, pod model.Pod) {
	card := &sim.cards[cardIndex]
	now := tickMillis(tick)
	switch classifySample(card, now, sim.profile.maxAgeMillis) {
	case sampleFuture:
		sim.result.FutureAccepts++
	case sampleMissing:
		sim.result.StaleAccepts++
		sim.result.MissingAccepts++
	case sampleFlagged:
		sim.result.StaleAccepts++
		sim.result.FlaggedAccepts++
	case sampleExpired:
		sim.result.StaleAccepts++
		sim.result.ExpiredAccepts++
	}
	trueFreeMemory := card.trace.memoryMiB - card.activeMemoryMiB - card.trace.hiddenMemory[tick]
	if trueFreeMemory < pod.MemoryMiB {
		sim.result.UnsafeMemoryAccepts++
	} else if sim.arm.useGate && trueFreeMemory < pod.MemoryMiB+sim.profile.marginMiB {
		sim.result.MarginBandAccepts++
	}
	trueFreeSlices := card.trace.sliceCount - card.activeSlices - card.trace.hiddenSlices[tick]
	if trueFreeSlices < pod.Slices {
		sim.result.UnsafeSliceAccepts++
	}
}

func classifySample(card *cardRuntime, nowMillis, maxAgeMillis int64) sampleClass {
	if card.sampleAtMillis > nowMillis {
		return sampleFuture
	}
	if card.sampleAtMillis <= 0 {
		return sampleMissing
	}
	if card.sampleFlagged {
		return sampleFlagged
	}
	if nowMillis-card.sampleAtMillis > maxAgeMillis {
		return sampleExpired
	}
	return sampleFresh
}

func (sim *simulation) rejectDeadlines(tick int) {
	for bookingIndex := range sim.bookings {
		b := &sim.bookings[bookingIndex]
		if b.state != bookingPlanned {
			continue
		}
		tracePod := &sim.trace.pods[b.podIndex]
		if tick >= tracePod.deadlineTick {
			podIndex := b.podIndex
			sim.cancelBooking(bookingIndex)
			sim.pods[podIndex].status = podRejected
			sim.result.DeadlineRejections++
		}
	}
	remaining := make([]int, 0, len(sim.pending))
	for _, podIndex := range sim.pending {
		pod := &sim.pods[podIndex]
		tracePod := &sim.trace.pods[podIndex]
		if pod.status == podPending && tracePod.arrivalTick <= tick && tick >= tracePod.deadlineTick {
			pod.status = podRejected
			sim.result.DeadlineRejections++
			continue
		}
		if pod.status == podPending {
			remaining = append(remaining, podIndex)
		}
	}
	sim.pending = remaining
}

func (sim *simulation) sampleTick(tick int) {
	activeTotal := int64(0)
	prestartHeldByCard := make([]int64, len(sim.cards))
	for bookingIndex := range sim.bookings {
		b := &sim.bookings[bookingIndex]
		if b.state == bookingPlanned && b.holdStartTick <= tick && tick < b.startTick {
			prestartHeldByCard[b.cardIndex] += b.memoryMiB
			sim.result.PrestartHoldMiBticks += b.memoryMiB
		}
	}
	evidenceHeldByCard := make([]int64, len(sim.cards))
	for _, release := range sim.pendingReleases {
		evidenceHeldByCard[release.cardIndex] += release.memoryMiB
		sim.result.EvidenceHeldMiBticks += release.memoryMiB
	}
	waiting := 0
	for podIndex := range sim.pods {
		pod := &sim.pods[podIndex]
		tracePod := &sim.trace.pods[podIndex]
		if tracePod.arrivalTick <= tick && (pod.status == podPending || pod.status == podPlanned) {
			waiting++
		}
	}
	sim.result.WaitingPodTicks += int64(waiting)
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		activeTotal += card.activeMemoryMiB
		if card.activeMemoryMiB+card.trace.hiddenMemory[tick] > card.trace.memoryMiB {
			sim.result.UnsafeMemoryCardTicks++
		}
		if card.activeSlices+card.trace.hiddenSlices[tick] > card.trace.sliceCount {
			sim.result.UnsafeSliceCardTicks++
		}
		held := prestartHeldByCard[cardIndex] + evidenceHeldByCard[cardIndex]
		idle := card.trace.memoryMiB - card.activeMemoryMiB - card.trace.hiddenMemory[tick] - held
		if idle > 0 {
			sim.result.IdleGapMiBticks += idle
		}
	}
	totalMemory := int64(0)
	for cardIndex := range sim.cards {
		totalMemory += sim.cards[cardIndex].trace.memoryMiB
	}
	if totalMemory > 0 {
		sim.utilizationSum += float64(activeTotal) * 100 / float64(totalMemory)
	}
}

func (sim *simulation) finish() {
	if ticks > 0 {
		sim.result.UtilizationPercent = sim.utilizationSum / float64(ticks)
	}
	sim.result.CapacityHeldMiBticks = sim.result.PrestartHoldMiBticks + sim.result.EvidenceHeldMiBticks
	for podIndex := range sim.trace.pods {
		pod := &sim.pods[podIndex]
		tracePod := &sim.trace.pods[podIndex]
		met := pod.status == podCompleted && pod.completionTick >= 0 && pod.completionTick <= tracePod.deadlineTick
		if !met {
			sim.result.DeadlineMisses++
		}
	}
	sim.result.WaitP50Ticks, sim.result.WaitP95Ticks = floorPercentiles(sim.waitTicks)
}

func floorPercentiles(values []int) (float64, float64) {
	if len(values) == 0 {
		return math.NaN(), math.NaN()
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)
	at := func(quantile float64) float64 {
		index := int(float64(len(sorted)-1) * quantile)
		if index < 0 {
			index = 0
		}
		if index >= len(sorted) {
			index = len(sorted) - 1
		}
		return float64(sorted[index])
	}
	return at(0.5), at(0.95)
}

func evaluateHypotheses(rows []rawRow) []hypothesisVerdict {
	gateArms := map[string]bool{
		"gate": true, "gate_contract": true, "gate_hold_safe": true,
		"gate_queue": true, "gate_contract_hold_safe_queue": true,
	}
	contractArms := map[string]bool{
		"gate_contract": true, "gate_contract_hold_safe_queue": true,
	}
	holdSafeArms := map[string]bool{
		"gate_hold_safe": true, "gate_contract_hold_safe_queue": true,
	}
	nonContractArms := []string{"declared_only", "gate", "gate_hold_safe", "gate_queue"}
	nonHoldSafeArms := []string{"declared_only", "gate", "gate_contract", "gate_queue"}

	h1a := true
	declaredUnsafeMemory := 0
	declaredStaleOrFuture := 0
	for _, row := range rows {
		if gateArms[row.Arm] {
			if row.UnsafeMemoryAccepts != 0 || row.StaleAccepts != 0 || row.FutureAccepts != 0 {
				h1a = false
			}
		}
		if row.Arm == "declared_only" {
			declaredUnsafeMemory += row.UnsafeMemoryAccepts
			declaredStaleOrFuture += row.StaleAccepts + row.FutureAccepts
		}
	}
	h1 := h1a && declaredUnsafeMemory > 0 && declaredStaleOrFuture > 0

	h2a := true
	for _, row := range rows {
		if contractArms[row.Arm] {
			if row.PrematureReleaseViolations != 0 || row.DuplicateRebindViolations != 0 {
				h2a = false
			}
		}
	}
	nonContractPremature := map[string]int{}
	nonContractDuplicate := map[string]int{}
	for _, row := range rows {
		if contractArms[row.Arm] {
			continue
		}
		nonContractPremature[row.Arm] += row.PrematureReleaseViolations
		nonContractDuplicate[row.Arm] += row.DuplicateRebindViolations
	}
	allNonContractPrematurePositive := true
	for _, arm := range nonContractArms {
		if nonContractPremature[arm] <= 0 {
			allNonContractPrematurePositive = false
		}
	}
	anyNonContractDuplicatePositive := false
	for _, arm := range nonContractArms {
		if nonContractDuplicate[arm] > 0 {
			anyNonContractDuplicatePositive = true
		}
	}
	h2 := h2a && allNonContractPrematurePositive && anyNonContractDuplicatePositive

	h3a := true
	for _, row := range rows {
		if holdSafeArms[row.Arm] && row.PrestartHoldConflicts != 0 {
			h3a = false
		}
	}
	legacyHoldConflicts := map[string]int{}
	totalLegacyHoldConflicts := 0
	for _, row := range rows {
		for _, arm := range nonHoldSafeArms {
			if row.Arm == arm {
				legacyHoldConflicts[arm] += row.PrestartHoldConflicts
				totalLegacyHoldConflicts += row.PrestartHoldConflicts
			}
		}
	}
	h3 := h3a && totalLegacyHoldConflicts > 0

	h4a := true
	strictImprovement := false
	gateTightWaiting := int64(0)
	queueTightWaiting := int64(0)
	for _, profile := range []string{"moderate", "harsh"} {
		gateMisses := 0
		queueMisses := 0
		for _, row := range rows {
			if row.Load != "tight" || row.StressProfile != profile {
				continue
			}
			if row.Arm == "gate" {
				gateMisses += row.DeadlineMisses
				gateTightWaiting += row.WaitingPodTicks
			}
			if row.Arm == "gate_queue" {
				queueMisses += row.DeadlineMisses
				queueTightWaiting += row.WaitingPodTicks
			}
		}
		if queueMisses > gateMisses {
			h4a = false
		}
		if queueMisses < gateMisses {
			strictImprovement = true
		}
	}
	h4b := queueTightWaiting >= gateTightWaiting
	h4 := h4a && strictImprovement && h4b

	h5a := true
	combinedUnsafe := 0
	combinedCapacityHeld := int64(0)
	combinedCompleted := 0
	gateCapacityHeld := int64(0)
	gateCompleted := 0
	for _, row := range rows {
		if row.Arm == "gate_contract_hold_safe_queue" {
			if row.UnsafeMemoryAccepts != 0 || row.StaleAccepts != 0 || row.FutureAccepts != 0 ||
				row.PrematureReleaseViolations != 0 || row.DuplicateRebindViolations != 0 ||
				row.PrestartHoldConflicts != 0 {
				h5a = false
			}
			combinedUnsafe += row.UnsafeMemoryAccepts
			combinedCapacityHeld += row.CapacityHeldMiBticks
			combinedCompleted += row.Completed
		}
		if row.Arm == "gate" {
			gateCapacityHeld += row.CapacityHeldMiBticks
			gateCompleted += row.Completed
		}
	}
	h5b := combinedCapacityHeld > gateCapacityHeld && combinedCompleted <= gateCompleted
	h5 := h5a && h5b

	return []hypothesisVerdict{
		{Name: "H1", Supported: h1},
		{Name: "H2", Supported: h2},
		{Name: "H3", Supported: h3},
		{Name: "H4", Supported: h4},
		{Name: "H5", Supported: h5},
	}
}

func writeCSV(path string, rows []rawRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	writer := csv.NewWriter(file)
	if err := writer.Write(csvHeader); err != nil {
		file.Close()
		return err
	}
	for _, row := range rows {
		if err := writer.Write(rowRecord(row)); err != nil {
			file.Close()
			return err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func rowRecord(row rawRow) []string {
	return []string{
		row.Load,
		row.StressProfile,
		strconv.FormatInt(row.Seed, 10),
		row.Arm,
		strconv.Itoa(row.Cards),
		strconv.Itoa(row.Pods),
		strconv.Itoa(row.Ticks),
		strconv.Itoa(row.NoiseSigmaMiB),
		strconv.FormatInt(row.NoiseBiasMiB, 10),
		strconv.Itoa(row.NoiseRhoPermille),
		strconv.FormatInt(row.NoiseBoundMiB, 10),
		strconv.FormatInt(row.MarginMiB, 10),
		strconv.FormatInt(row.MaxAgeMillis, 10),
		strconv.Itoa(row.RefreshTicks),
		strconv.Itoa(row.HoldBeforeTicks),
		strconv.Itoa(row.PodGoneEvidenceDelayTicks),
		strconv.Itoa(row.UnprepareEvidenceDelayTicks),
		strconv.FormatInt(row.HiddenMemoryMaxMiB, 10),
		strconv.FormatInt(row.HiddenMemoryStepMiB, 10),
		strconv.Itoa(row.HiddenSliceMax),
		strconv.Itoa(row.Attempts),
		strconv.Itoa(row.PlannedBookings),
		strconv.Itoa(row.PlanningRejects),
		strconv.Itoa(row.Started),
		strconv.Itoa(row.Completed),
		strconv.Itoa(row.DeadlineMisses),
		strconv.Itoa(row.DeadlineRejections),
		strconv.Itoa(row.UnsafeMemoryAccepts),
		strconv.Itoa(row.UnsafeSliceAccepts),
		strconv.Itoa(row.StaleAccepts),
		strconv.Itoa(row.FutureAccepts),
		strconv.Itoa(row.MissingAccepts),
		strconv.Itoa(row.FlaggedAccepts),
		strconv.Itoa(row.ExpiredAccepts),
		strconv.Itoa(row.MarginBandAccepts),
		strconv.Itoa(row.PrestartHoldConflicts),
		strconv.Itoa(row.PrematureReleaseViolations),
		strconv.Itoa(row.DuplicateRebindViolations),
		strconv.Itoa(row.ActivationGateRejects),
		strconv.Itoa(row.BindFailures),
		strconv.Itoa(row.UnsafeMemoryCardTicks),
		strconv.Itoa(row.UnsafeSliceCardTicks),
		strconv.FormatInt(row.WaitingPodTicks, 10),
		formatFloat(row.WaitP50Ticks),
		formatFloat(row.WaitP95Ticks),
		formatFloat(row.UtilizationPercent),
		strconv.FormatInt(row.IdleGapMiBticks, 10),
		strconv.FormatInt(row.PrestartHoldMiBticks, 10),
		strconv.FormatInt(row.EvidenceHeldMiBticks, 10),
		strconv.FormatInt(row.CapacityHeldMiBticks, 10),
		strconv.Itoa(row.OracleInvariantViolations),
	}
}

func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}
