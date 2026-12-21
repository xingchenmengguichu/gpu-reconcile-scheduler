// Command telemetry-queue runs the pre-registered telemetry freshness, noise,
// and adaptation queue simulation. It writes one deterministic CSV row per
// run; hypotheses and thresholds live in README.md.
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
	ticks                        = 60
	arrivalTicks                 = 20
	deadlineTicks                = 30
	cardMemoryMiB          int64 = 4_096
	cardSliceCount               = 8
	logicalClockStepMillis int64 = 1_000
	ambientStepMiB         int64 = 32
	ambientPeriodTicks           = 4
	futureOffsetMillis     int64 = 60_000
	baselineExpiredMillis  int64 = 2_000
	waitFreshMaxAgeMillis  int64 = 1_000
	waitFreshMarginMiB     int64 = 256
	adaptiveMarginCapMiB   int64 = 512
	faultModulus                 = 17
)

const (
	armDeclaredOnly   = "declared_only"
	armGate           = "gate"
	armGateOffAge     = "gate_off_age"
	armAdaptiveMargin = "adaptive_margin"
	armWaitFresh      = "wait_fresh"
)

const (
	profileFast2000 = "fast_2000"
	profileSlow2000 = "slow_2000"
	profileSlow1000 = "slow_1000"
	profileSlowOff  = "slow_off"
)

type loadProfile struct {
	name      string
	cardCount int
	podCount  int
}

type telemetryProfile struct {
	name         string
	refreshTicks int
	maxAgeMillis int64
}

type armConfig struct {
	arm       string
	profile   telemetryProfile
	marginMiB int64
}

var loadProfiles = []loadProfile{
	{name: "light", cardCount: 10, podCount: 120},
	{name: "medium", cardCount: 7, podCount: 160},
	{name: "tight", cardCount: 5, podCount: 200},
}

var noiseSigmas = []int{0, 64}

var seedList = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

var podSizesMiB = []int64{256, 512, 1_024}

var (
	profileFast2000Value = telemetryProfile{name: profileFast2000, refreshTicks: 2, maxAgeMillis: 2_000}
	profileSlow2000Value = telemetryProfile{name: profileSlow2000, refreshTicks: 4, maxAgeMillis: 2_000}
	profileSlow1000Value = telemetryProfile{name: profileSlow1000, refreshTicks: 4, maxAgeMillis: 1_000}
	profileSlowOffValue  = telemetryProfile{name: profileSlowOff, refreshTicks: 4, maxAgeMillis: 0}
)

var configurations = []armConfig{
	{arm: armDeclaredOnly, profile: profileSlow2000Value, marginMiB: 0},
	{arm: armGate, profile: profileSlow2000Value, marginMiB: 0},
	{arm: armGate, profile: profileSlow2000Value, marginMiB: 64},
	{arm: armGate, profile: profileSlow2000Value, marginMiB: 128},
	{arm: armGate, profile: profileSlow2000Value, marginMiB: 256},
	{arm: armAdaptiveMargin, profile: profileSlow2000Value, marginMiB: 0},
	{arm: armWaitFresh, profile: profileSlow2000Value, marginMiB: 256},
	{arm: armGate, profile: profileFast2000Value, marginMiB: 128},
	{arm: armAdaptiveMargin, profile: profileFast2000Value, marginMiB: 0},
	{arm: armGate, profile: profileSlow1000Value, marginMiB: 128},
	{arm: armAdaptiveMargin, profile: profileSlow1000Value, marginMiB: 0},
	{arm: armGateOffAge, profile: profileSlowOffValue, marginMiB: 128},
}

type tracePod struct {
	pod           model.Pod
	arrivalTick   int
	durationTicks int
	deadlineTick  int
}

type trace struct {
	load          loadProfile
	seed          int64
	pods          []tracePod
	ambientByCard [][]int64
}

type cardState struct {
	id                 string
	node               string
	memoryMiB          int64
	sliceCount         int
	activeMemoryMiB    int64
	committedMemoryMiB int64
	activeSlices       int
	committedSlices    int
	sampleFreeMiB      int64
	sampleCommittedMiB int64
	sampleAtMillis     int64
	sampleFlagged      bool
}

type podStatus int

const (
	podPending podStatus = iota
	podRunning
	podCompleted
	podRejected
)

type podState struct {
	status         podStatus
	cardIndex      int
	leaseID        string
	bindTick       int
	endTick        int
	completionTick int
}

type sampleClass int

const (
	sampleFresh sampleClass = iota
	sampleFuture
	sampleMissing
	sampleFlagged
	sampleExpired
)

type rawRow struct {
	Load                  string
	Seed                  int64
	Arm                   string
	Profile               string
	NoiseSigmaMiB         int
	NoiseBiasMiB          int64
	RefreshTicks          int
	MaxAgeMillis          int64
	MarginMiB             int64
	Cards                 int
	Pods                  int
	Ticks                 int
	Attempts              int
	Started               int
	Completed             int
	DeadlineMisses        int
	DeadlineRejections    int
	UnsafeAdmits          int
	StaleAccepts          int
	FutureAccepts         int
	ExpiredAccepts        int
	FlaggedAccepts        int
	MissingAccepts        int
	MarginBandAccepts     int
	MarginBandRejects     int
	TrueShortfallRejects  int
	FalseRejects          int
	SliceRejects          int
	WaitP50Ticks          float64
	WaitP95Ticks          float64
	WaitingPodTicks       int64
	UtilizationPercent    float64
	EffectiveMarginMinMiB int64
	EffectiveMarginMaxMiB int64
}

var csvHeader = []string{
	"load", "seed", "arm", "profile", "noise_sigma_mib", "noise_bias_mib",
	"refresh_ticks", "max_age_millis", "margin_mib", "cards", "pods", "ticks",
	"attempts", "started", "completed", "deadline_misses", "deadline_rejections",
	"unsafe_admits", "stale_accepts", "future_accepts", "expired_accepts",
	"flagged_accepts", "missing_accepts", "margin_band_accepts",
	"margin_band_rejects", "true_shortfall_rejects", "false_rejects",
	"slice_rejects", "wait_p50_ticks", "wait_p95_ticks", "waiting_pod_ticks",
	"utilization_pct", "effective_margin_min_mib", "effective_margin_max_mib",
}

type simulation struct {
	trace              trace
	config             armConfig
	sigma              int
	biasMiB            int64
	rng                *rand.Rand
	cards              []cardState
	pods               []podState
	pending            []int
	nextArrival        int
	leases             *lease.Manager
	result             rawRow
	waitTicks          []int
	utilizationSum     float64
	marginSeen         bool
	effectiveMarginMin int64
	effectiveMarginMax int64
}

func main() {
	outPath := flag.String("out", "experiments/telemetry-queue/data/telemetry-queue.csv", "CSV output path")
	flag.Parse()

	rows := runGrid()
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, "telemetry-queue:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func runGrid() []rawRow {
	rows := make([]rawRow, 0, len(loadProfiles)*len(seedList)*len(noiseSigmas)*len(configurations))
	for _, load := range loadProfiles {
		for _, seed := range seedList {
			generated := buildTrace(load, seed)
			for _, sigma := range noiseSigmas {
				for _, config := range configurations {
					rows = append(rows, runConfiguration(generated, sigma, config))
				}
			}
		}
	}
	return rows
}

func buildTrace(load loadProfile, seed int64) trace {
	random := rand.New(rand.NewSource(seedForTrace(load.name, seed)))
	pods := make([]tracePod, load.podCount)
	for index := range pods {
		size := podSizesMiB[random.Intn(len(podSizesMiB))]
		duration := 2 + random.Intn(7)
		arrival := index * arrivalTicks / load.podCount
		deadline := arrival + deadlineTicks
		pods[index] = tracePod{
			pod: model.Pod{
				ID:             fmt.Sprintf("pod-%04d", index),
				Slices:         1,
				MemoryMiB:      size,
				DurationMillis: int64(duration),
				SubmitMillis:   int64(arrival),
				DeadlineMillis: int64(deadline),
				Tenant:         "tenant-a",
			},
			arrivalTick:   arrival,
			durationTicks: duration,
			deadlineTick:  deadline,
		}
	}
	ambientByCard := make([][]int64, load.cardCount)
	for cardIndex := range ambientByCard {
		values := make([]int64, ticks)
		phase := (3*cardIndex + int(seed)) % ambientPeriodTicks
		for tick := 0; tick < ticks; tick++ {
			if ((tick+phase)/ambientPeriodTicks)%2 == 0 {
				values[tick] = ambientStepMiB
			}
		}
		ambientByCard[cardIndex] = values
	}
	return trace{load: load, seed: seed, pods: pods, ambientByCard: ambientByCard}
}

func seedForTrace(loadName string, seed int64) int64 {
	hash := fnv.New64a()
	fmt.Fprintf(hash, "%s/%d", loadName, seed)
	return int64(hash.Sum64())
}

func seedForNoise(loadName string, seed int64, sigma, refreshTicks int) int64 {
	hash := fnv.New64a()
	fmt.Fprintf(hash, "%s/%d/sigma=%d/refresh=%d", loadName, seed, sigma, refreshTicks)
	return int64(hash.Sum64())
}

func runConfiguration(generated trace, sigma int, config armConfig) rawRow {
	sim := newSimulation(generated, sigma, config)
	for tick := 0; tick < ticks; tick++ {
		now := nowMillis(tick)
		if tick%config.profile.refreshTicks == 0 {
			sim.refreshTelemetry(tick, now)
		}
		sim.processCompletions(tick)
		sim.addArrivals(tick)
		sim.admitPending(tick, now)
		sim.rejectDeadlines(tick)
		sim.sampleTick(tick)
	}
	sim.finish()
	return sim.result
}

func newSimulation(generated trace, sigma int, config armConfig) *simulation {
	cards := make([]cardState, generated.load.cardCount)
	for cardIndex := range cards {
		cards[cardIndex] = cardState{
			id:                 fmt.Sprintf("card-%02d", cardIndex),
			node:               fmt.Sprintf("node-%d", cardIndex/4),
			memoryMiB:          cardMemoryMiB,
			sliceCount:         cardSliceCount,
			sampleFreeMiB:      cardMemoryMiB,
			sampleCommittedMiB: 0,
			sampleAtMillis:     0,
			sampleFlagged:      false,
		}
	}
	pods := make([]podState, len(generated.pods))
	for podIndex := range pods {
		pods[podIndex] = podState{
			status:         podPending,
			cardIndex:      -1,
			completionTick: -1,
		}
	}
	bias := int64(sigma / 2)
	return &simulation{
		trace:   generated,
		config:  config,
		sigma:   sigma,
		biasMiB: bias,
		rng:     rand.New(rand.NewSource(seedForNoise(generated.load.name, generated.seed, sigma, config.profile.refreshTicks))),
		cards:   cards,
		pods:    pods,
		leases:  lease.New(),
		result: rawRow{
			Load:          generated.load.name,
			Seed:          generated.seed,
			Arm:           config.arm,
			Profile:       config.profile.name,
			NoiseSigmaMiB: sigma,
			NoiseBiasMiB:  bias,
			RefreshTicks:  config.profile.refreshTicks,
			MaxAgeMillis:  effectiveMaxAgeMillis(config),
			MarginMiB:     config.marginMiB,
			Cards:         generated.load.cardCount,
			Pods:          generated.load.podCount,
			Ticks:         ticks,
			WaitP50Ticks:  math.NaN(),
			WaitP95Ticks:  math.NaN(),
		},
	}
}

func effectiveMaxAgeMillis(config armConfig) int64 {
	switch config.arm {
	case armDeclaredOnly:
		return 0
	case armWaitFresh:
		return waitFreshMaxAgeMillis
	default:
		return config.profile.maxAgeMillis
	}
}

func nowMillis(tick int) int64 {
	return int64(tick+1) * logicalClockStepMillis
}

func (sim *simulation) ambient(cardIndex, tick int) int64 {
	return sim.trace.ambientByCard[cardIndex][tick]
}

func (sim *simulation) refreshTelemetry(tick int, now int64) {
	refreshIndex := tick / sim.config.profile.refreshTicks
	for cardIndex := range sim.cards {
		z := sim.rng.NormFloat64()
		clipped := clipGaussian(z)
		noise := int64(math.Round(float64(sim.sigma)*clipped)) + sim.biasMiB
		faultSlot := (3*refreshIndex + 5*cardIndex) % faultModulus
		card := &sim.cards[cardIndex]
		switch faultSlot {
		case 0:
			sim.applySample(cardIndex, tick, noise)
			card.sampleAtMillis = now + futureOffsetMillis
			card.sampleFlagged = false
		case 5:
			card.sampleAtMillis = 0
			card.sampleFlagged = false
		case 10:
			sim.applySample(cardIndex, tick, noise)
			card.sampleAtMillis = now
			card.sampleFlagged = true
		default:
			sim.applySample(cardIndex, tick, noise)
			card.sampleAtMillis = now
			card.sampleFlagged = false
		}
	}
}

func (sim *simulation) applySample(cardIndex, tick int, noise int64) {
	card := &sim.cards[cardIndex]
	trueFreeSample := card.memoryMiB - card.committedMemoryMiB - sim.ambient(cardIndex, tick)
	measured := trueFreeSample + noise
	card.sampleFreeMiB = clampMemory(measured, card.memoryMiB)
	card.sampleCommittedMiB = card.committedMemoryMiB
}

func clipGaussian(value float64) float64 {
	if value < -3 {
		return -3
	}
	if value > 3 {
		return 3
	}
	return value
}

func clampMemory(value, capacity int64) int64 {
	if value < 0 {
		return 0
	}
	if value > capacity {
		return capacity
	}
	return value
}

func (sim *simulation) processCompletions(tick int) {
	for podIndex := range sim.pods {
		state := &sim.pods[podIndex]
		if state.status != podRunning || state.endTick > tick {
			continue
		}
		pod := sim.trace.pods[podIndex].pod
		card := &sim.cards[state.cardIndex]
		card.activeMemoryMiB -= pod.MemoryMiB
		card.committedMemoryMiB -= pod.MemoryMiB
		card.activeSlices -= pod.Slices
		card.committedSlices -= pod.Slices
		state.status = podCompleted
		state.completionTick = tick
		sim.leases.Release(state.leaseID, model.LeaseReleased, nowMillis(tick))
		sim.result.Completed++
	}
}

func (sim *simulation) addArrivals(tick int) {
	for sim.nextArrival < len(sim.trace.pods) && sim.trace.pods[sim.nextArrival].arrivalTick <= tick {
		sim.pending = append(sim.pending, sim.nextArrival)
		sim.nextArrival++
	}
}

func (sim *simulation) admitPending(tick int, now int64) {
	if len(sim.pending) == 0 {
		return
	}
	remaining := make([]int, 0, len(sim.pending))
	for _, podIndex := range sim.pending {
		sim.result.Attempts++
		cardIndex, admitted, marginMiB := sim.chooseCard(podIndex, tick, now)
		if !admitted {
			sim.classifyReject(podIndex, tick, now)
			remaining = append(remaining, podIndex)
			continue
		}
		sim.recordAccepted(podIndex, cardIndex, tick, now, marginMiB)
		sim.bindPod(podIndex, cardIndex, tick)
	}
	sim.pending = remaining
}

func (sim *simulation) chooseCard(podIndex, tick int, now int64) (int, bool, int64) {
	pod := sim.trace.pods[podIndex].pod
	checker := feasibility.Checker{}
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		switch sim.config.arm {
		case armDeclaredOnly:
			view := sim.declaredView(card, now)
			if checker.Check(pod, view).Admit {
				return cardIndex, true, 0
			}
		case armGate, armGateOffAge:
			marginMiB := sim.config.marginMiB
			sim.observeMargin(marginMiB)
			view := sim.measuredView(card)
			gate := reconcile.Gate{
				MarginMiB:    marginMiB,
				MaxAgeMillis: sim.config.profile.maxAgeMillis,
				NowMillis:    now,
			}
			if gate.Check(pod, view).Admit && checker.Check(pod, view).Admit {
				return cardIndex, true, marginMiB
			}
		case armAdaptiveMargin:
			marginMiB := sim.adaptiveMargin(card, now)
			sim.observeMargin(marginMiB)
			view := sim.measuredView(card)
			gate := reconcile.Gate{
				MarginMiB:    marginMiB,
				MaxAgeMillis: sim.config.profile.maxAgeMillis,
				NowMillis:    now,
			}
			if gate.Check(pod, view).Admit && checker.Check(pod, view).Admit {
				return cardIndex, true, marginMiB
			}
		case armWaitFresh:
			marginMiB := waitFreshMarginMiB
			sim.observeMargin(marginMiB)
			view := sim.measuredView(card)
			gate := reconcile.Gate{
				MarginMiB:    marginMiB,
				MaxAgeMillis: waitFreshMaxAgeMillis,
				NowMillis:    now,
			}
			if gate.Check(pod, view).Admit && checker.Check(pod, view).Admit {
				return cardIndex, true, marginMiB
			}
		}
	}
	return -1, false, 0
}

func (sim *simulation) declaredView(card *cardState, now int64) model.Card {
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
		MeasuredAtMillis: now,
	}
}

func (sim *simulation) measuredView(card *cardState) model.Card {
	delta := card.committedMemoryMiB - card.sampleCommittedMiB
	measuredFree := clampMemory(card.sampleFreeMiB-delta, card.memoryMiB)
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
		MeasuredAtMillis: card.sampleAtMillis,
		Stale:            card.sampleFlagged,
	}
}

func (sim *simulation) adaptiveMargin(card *cardState, now int64) int64 {
	bound := int64(3*sim.sigma+sim.sigma/2) + ambientStepMiB
	maxAge := sim.config.profile.maxAgeMillis
	age := now - card.sampleAtMillis
	if age < 0 {
		age = 0
	}
	if age > maxAge {
		age = maxAge
	}
	extra := (bound*age + maxAge - 1) / maxAge
	marginMiB := bound + extra
	if marginMiB > adaptiveMarginCapMiB {
		marginMiB = adaptiveMarginCapMiB
	}
	return marginMiB
}

func (sim *simulation) observeMargin(marginMiB int64) {
	if !sim.marginSeen {
		sim.marginSeen = true
		sim.effectiveMarginMin = marginMiB
		sim.effectiveMarginMax = marginMiB
		return
	}
	if marginMiB < sim.effectiveMarginMin {
		sim.effectiveMarginMin = marginMiB
	}
	if marginMiB > sim.effectiveMarginMax {
		sim.effectiveMarginMax = marginMiB
	}
}

func (sim *simulation) effectiveMarginForOracle(card *cardState, now int64) int64 {
	switch sim.config.arm {
	case armDeclaredOnly:
		return 0
	case armAdaptiveMargin:
		return sim.adaptiveMargin(card, now)
	case armWaitFresh:
		return waitFreshMarginMiB
	default:
		return sim.config.marginMiB
	}
}

func (sim *simulation) classifyReject(podIndex, tick int, now int64) {
	pod := sim.trace.pods[podIndex].pod
	sliceFeasible := false
	var bestTrueFree int64
	safeForPolicy := false
	for cardIndex := range sim.cards {
		card := &sim.cards[cardIndex]
		if card.activeSlices+pod.Slices > card.sliceCount {
			continue
		}
		trueFree := card.memoryMiB - card.activeMemoryMiB - sim.ambient(cardIndex, tick)
		if !sliceFeasible || trueFree > bestTrueFree {
			bestTrueFree = trueFree
		}
		sliceFeasible = true
		marginMiB := sim.effectiveMarginForOracle(card, now)
		if trueFree >= pod.MemoryMiB+marginMiB {
			safeForPolicy = true
		}
	}
	switch {
	case !sliceFeasible:
		sim.result.SliceRejects++
	case bestTrueFree < pod.MemoryMiB:
		sim.result.TrueShortfallRejects++
	case safeForPolicy:
		sim.result.FalseRejects++
	default:
		sim.result.MarginBandRejects++
	}
}

func (sim *simulation) recordAccepted(podIndex, cardIndex, tick int, now int64, marginMiB int64) {
	pod := sim.trace.pods[podIndex].pod
	card := &sim.cards[cardIndex]
	trueFreeBefore := card.memoryMiB - card.activeMemoryMiB - sim.ambient(cardIndex, tick)
	switch {
	case trueFreeBefore < pod.MemoryMiB:
		sim.result.UnsafeAdmits++
	case trueFreeBefore < pod.MemoryMiB+marginMiB:
		sim.result.MarginBandAccepts++
	}
	classification := classifySample(card, now, sim.result.MaxAgeMillis)
	switch classification {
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
}

func classifySample(card *cardState, nowMillis, maxAgeMillis int64) sampleClass {
	if card.sampleAtMillis > nowMillis {
		return sampleFuture
	}
	if card.sampleAtMillis <= 0 {
		return sampleMissing
	}
	if card.sampleFlagged {
		return sampleFlagged
	}
	threshold := maxAgeMillis
	if threshold <= 0 {
		threshold = baselineExpiredMillis
	}
	if nowMillis-card.sampleAtMillis > threshold {
		return sampleExpired
	}
	return sampleFresh
}

func (sim *simulation) bindPod(podIndex, cardIndex, tick int) {
	card := &sim.cards[cardIndex]
	podTrace := sim.trace.pods[podIndex]
	pod := podTrace.pod
	card.activeMemoryMiB += pod.MemoryMiB
	card.committedMemoryMiB += pod.MemoryMiB
	card.activeSlices += pod.Slices
	card.committedSlices += pod.Slices
	placement := model.Placement{Node: card.node, CardID: card.id}
	leaseRecord := sim.leases.Acquire(pod, placement, nowMillis(tick))
	sim.pods[podIndex] = podState{
		status:         podRunning,
		cardIndex:      cardIndex,
		leaseID:        leaseRecord.ID,
		bindTick:       tick,
		endTick:        tick + podTrace.durationTicks,
		completionTick: -1,
	}
	sim.result.Started++
	sim.waitTicks = append(sim.waitTicks, tick-podTrace.arrivalTick)
}

func (sim *simulation) rejectDeadlines(tick int) {
	if len(sim.pending) == 0 {
		return
	}
	remaining := make([]int, 0, len(sim.pending))
	for _, podIndex := range sim.pending {
		if tick >= sim.trace.pods[podIndex].deadlineTick {
			sim.pods[podIndex].status = podRejected
			sim.result.DeadlineRejections++
			continue
		}
		remaining = append(remaining, podIndex)
	}
	sim.pending = remaining
}

func (sim *simulation) sampleTick(tick int) {
	activeTotal := int64(0)
	for cardIndex := range sim.cards {
		activeTotal += sim.cards[cardIndex].activeMemoryMiB
	}
	totalMemory := int64(len(sim.cards)) * cardMemoryMiB
	if totalMemory > 0 {
		sim.utilizationSum += float64(activeTotal) * 100 / float64(totalMemory)
	}
	sim.result.WaitingPodTicks += int64(len(sim.pending))
}

func (sim *simulation) finish() {
	if ticks > 0 {
		sim.result.UtilizationPercent = sim.utilizationSum / float64(ticks)
	}
	sim.result.WaitP50Ticks, sim.result.WaitP95Ticks = waitPercentiles(sim.waitTicks)
	misses := 0
	for podIndex := range sim.trace.pods {
		podTrace := sim.trace.pods[podIndex]
		state := sim.pods[podIndex]
		met := state.status == podCompleted && state.completionTick <= podTrace.deadlineTick
		if !met {
			misses++
		}
	}
	sim.result.DeadlineMisses = misses
	if sim.marginSeen {
		sim.result.EffectiveMarginMinMiB = sim.effectiveMarginMin
		sim.result.EffectiveMarginMaxMiB = sim.effectiveMarginMax
	} else if sim.config.arm == armDeclaredOnly {
		sim.result.EffectiveMarginMinMiB = 0
		sim.result.EffectiveMarginMaxMiB = 0
	} else {
		sim.result.EffectiveMarginMinMiB = sim.config.marginMiB
		sim.result.EffectiveMarginMaxMiB = sim.config.marginMiB
	}
}

func waitPercentiles(values []int) (float64, float64) {
	if len(values) == 0 {
		return math.NaN(), math.NaN()
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)
	at := func(quantile float64) float64 {
		return float64(sorted[int(float64(len(sorted)-1)*quantile)])
	}
	return at(0.5), at(0.95)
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
		strconv.FormatInt(row.Seed, 10),
		row.Arm,
		row.Profile,
		strconv.Itoa(row.NoiseSigmaMiB),
		strconv.FormatInt(row.NoiseBiasMiB, 10),
		strconv.Itoa(row.RefreshTicks),
		strconv.FormatInt(row.MaxAgeMillis, 10),
		strconv.FormatInt(row.MarginMiB, 10),
		strconv.Itoa(row.Cards),
		strconv.Itoa(row.Pods),
		strconv.Itoa(row.Ticks),
		strconv.Itoa(row.Attempts),
		strconv.Itoa(row.Started),
		strconv.Itoa(row.Completed),
		strconv.Itoa(row.DeadlineMisses),
		strconv.Itoa(row.DeadlineRejections),
		strconv.Itoa(row.UnsafeAdmits),
		strconv.Itoa(row.StaleAccepts),
		strconv.Itoa(row.FutureAccepts),
		strconv.Itoa(row.ExpiredAccepts),
		strconv.Itoa(row.FlaggedAccepts),
		strconv.Itoa(row.MissingAccepts),
		strconv.Itoa(row.MarginBandAccepts),
		strconv.Itoa(row.MarginBandRejects),
		strconv.Itoa(row.TrueShortfallRejects),
		strconv.Itoa(row.FalseRejects),
		strconv.Itoa(row.SliceRejects),
		formatMetric(row.WaitP50Ticks),
		formatMetric(row.WaitP95Ticks),
		strconv.FormatInt(row.WaitingPodTicks, 10),
		formatMetric(row.UtilizationPercent),
		strconv.FormatInt(row.EffectiveMarginMinMiB, 10),
		strconv.FormatInt(row.EffectiveMarginMaxMiB, 10),
	}
}

func formatMetric(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}
