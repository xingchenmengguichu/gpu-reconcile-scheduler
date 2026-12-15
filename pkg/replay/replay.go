// Package replay runs a deterministic multi-tenant trace through the reference
// core. It compares the declared-only path, the reconciliation gate, and the
// gate plus the score at a larger scale than the small named scenarios. It is a
// simulation, not a cluster or upstream benchmark.
package replay

import (
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	// Pods is the trace size.
	Pods = 1000
	// Cards is the simulated fleet: four nodes, eight cards each.
	Cards = 32
	// Ticks is the replay window. Pods arrive in the first twenty ticks.
	Ticks = 60
	// HiddenHoldMiB is undeclared usage per card for the first HiddenTicks.
	HiddenHoldMiB int64 = 1024
	// HiddenTicks is the part of the run with the undeclared holder.
	HiddenTicks = 18
	// StaleWindowTicks is the window used by the stale-sample fairness view.
	StaleWindowTicks = 5
	// LatencyCards and LatencyTenants size the in-process decision probe.
	LatencyCards   = 10_000
	LatencyTenants = 1_000
)

const cardMemoryMiB int64 = 16_384

// Config parameterizes one replay. DefaultConfig reproduces the published
// trace exactly; the dense scenarios vary the fleet and pod sizes.
type Config struct {
	Pods             int
	Cards            int
	CardsPerNode     int
	Ticks            int
	ArrivalTicks     int
	HiddenHoldMiB    int64
	HiddenTicks      int
	StaleWindowTicks int
	CardMemoryMiB    int64
	CardSliceCount   int
	// PodSizesMiB cycles over the pods in order.
	PodSizesMiB []int64
	// TenantPlan cycles by pod index; it also fixes each tenant's target
	// share (count of entries / plan length).
	TenantPlan     []string
	SensitiveEvery int
	GateMarginMiB  int64
	Weights        scoring.Weights
	// Seed zero reproduces the published deterministic trace. A non-zero seed
	// varies pod sizes and durations with a fixed PRNG; arrivals stay sorted.
	Seed int64
	// DeadlineTicks, when positive, gives each pod an absolute deadline at
	// arrival + DeadlineTicks. Zero means no deadline.
	DeadlineTicks int
}

// DefaultConfig is the published trace profile.
func DefaultConfig() Config {
	return Config{
		Pods:             1000,
		Cards:            32,
		CardsPerNode:     8,
		Ticks:            60,
		ArrivalTicks:     20,
		HiddenHoldMiB:    1024,
		HiddenTicks:      18,
		StaleWindowTicks: 5,
		CardMemoryMiB:    16_384,
		CardSliceCount:   8,
		PodSizesMiB:      []int64{1024, 2048, 4096, 8192},
		TenantPlan:       []string{"tenant-a", "tenant-a", "tenant-a", "tenant-a", "tenant-a", "tenant-b", "tenant-b", "tenant-b", "tenant-c", "tenant-c"},
		SensitiveEvery:   10,
		GateMarginMiB:    512,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	}
}

// TenantTargets derives each tenant's target share in percent from the plan.
func (c Config) TenantTargets() map[string]float64 {
	counts := make(map[string]int)
	for _, tenant := range c.TenantPlan {
		counts[tenant]++
	}
	targets := make(map[string]float64, len(counts))
	for tenant, count := range counts {
		targets[tenant] = float64(count) * 100 / float64(len(c.TenantPlan))
	}
	return targets
}

// PathResult is one admission policy's trace result.
type PathResult struct {
	Started          int
	StartupFailures  int
	MedianPlaceTicks float64
	P95PlaceTicks    float64
	// SliceFillPeakPct is the peak fleet-wide used-slice share, in percent.
	SliceFillPeakPct float64
	// MemFillPeakPct is the peak fleet-wide used-memory share, in percent.
	MemFillPeakPct float64
	// CardsUsedPeak is the peak number of cards holding at least one lease.
	CardsUsedPeak int
	// PodsPerCardPeak is the peak active pods per occupied card.
	PodsPerCardPeak float64
	// Completed is the number of pods that finished within the trace window.
	Completed int
	// DeadlineMisses counts deadline-bearing pods that did not finish by
	// their deadline or never finished.
	DeadlineMisses int
	// JCTMedianTicks and JCTP95Ticks are completion time minus arrival for
	// completed pods, in ticks.
	JCTMedianTicks float64
	JCTP95Ticks    float64
}

// FairnessResult compares a stale window with the cumulative run.
type FairnessResult struct {
	StalePP      float64
	CumulativePP float64
}

// Results is the complete trace output.
type Results struct {
	Declared PathResult
	Gate     PathResult
	Scored   PathResult
	Fairness FairnessResult
}

type tracePod struct {
	model.Pod
	arrival  int
	duration int
}

type completion struct {
	leaseID  string
	tick     int
	arrival  int
	deadline int64
}

type world struct {
	dir         *directory.Directory
	exec        *execute.Executor
	result      PathResult
	placeTicks  []int
	jctTicks    []int
	completions []completion
	tenantUsage map[string]float64
	tickUsage   map[int]map[string]float64
	active      int
	deadlineMet int
}

// Run executes the deterministic trace and the latency probe.
func Run() Results {
	return RunConfig(DefaultConfig())
}

// RunConfig executes the trace with an explicit profile. Run() is
// RunConfig(DefaultConfig()).
func RunConfig(cfg Config) Results {
	var results Results
	results.Declared, _ = RunPath("declared", cfg, cfg.Weights)
	results.Gate, _ = RunPath("gate", cfg, cfg.Weights)
	results.Scored, results.Fairness = RunPath("scored", cfg, cfg.Weights)
	return results
}

// RunPath runs one admission policy: "declared", "gate", or "scored".
func RunPath(kind string, cfg Config, weights scoring.Weights) (PathResult, FairnessResult) {
	w := newWorld(initialCards(cfg))
	pods := tracePods(cfg)
	pending := make([]tracePod, 0, cfg.Pods)
	next := 0

	for tick := 0; tick < cfg.Ticks; tick++ {
		if tick == cfg.HiddenTicks {
			releaseHold(w.dir, tick, cfg.HiddenHoldMiB)
		}
		w.complete(tick, cfg)
		for next < len(pods) && pods[next].arrival <= tick {
			pending = append(pending, pods[next])
			next++
		}
		retry := make([]tracePod, 0, len(pending))
		for _, pod := range pending {
			started, startupFailure := try(w, kind, pod, tick, cfg, weights)
			if started {
				continue
			}
			if startupFailure {
				w.result.StartupFailures++
			}
			retry = append(retry, pod)
		}
		pending = retry
		w.sample()
	}

	w.result.MedianPlaceTicks, w.result.P95PlaceTicks = percentiles(w.placeTicks)
	w.result.JCTMedianTicks, w.result.JCTP95Ticks = percentiles(w.jctTicks)
	deadlinePods := 0
	for _, pod := range pods {
		if pod.DeadlineMillis > 0 {
			deadlinePods++
		}
	}
	w.result.DeadlineMisses = deadlinePods - w.deadlineMet
	return w.result, fairness(w.tenantUsage, w.tickUsage, cfg)
}

func initialCards(cfg Config) []model.Card {
	cardsPerNode := cfg.CardsPerNode
	if cardsPerNode < 1 {
		cardsPerNode = 1
	}
	cards := make([]model.Card, cfg.Cards)
	for i := range cards {
		hold := cfg.HiddenHoldMiB
		if hold > cfg.CardMemoryMiB {
			hold = cfg.CardMemoryMiB
		}
		cards[i] = model.Card{
			ID:               fmt.Sprintf("card-%02d", i),
			Node:             fmt.Sprintf("node-%d", i/cardsPerNode),
			Form:             model.FormTimeSlice,
			SliceCount:       cfg.CardSliceCount,
			MemoryMiB:        cfg.CardMemoryMiB,
			DeclaredFreeMiB:  cfg.CardMemoryMiB,
			MeasuredFreeMiB:  cfg.CardMemoryMiB - hold,
			MeasuredUsedMiB:  hold,
			MeasuredAtMillis: 0,
		}
	}
	return cards
}

func tracePods(cfg Config) []tracePod {
	sizes := cfg.PodSizesMiB
	if len(sizes) == 0 {
		sizes = []int64{1024}
	}
	plan := cfg.TenantPlan
	if len(plan) == 0 {
		plan = []string{"tenant-a"}
	}
	sensitiveEvery := cfg.SensitiveEvery
	if sensitiveEvery < 1 {
		sensitiveEvery = cfg.Pods + 1
	}
	arrivalSpan := cfg.ArrivalTicks
	if arrivalSpan < 1 {
		arrivalSpan = 1
	}
	var rng *rand.Rand
	if cfg.Seed != 0 {
		rng = rand.New(rand.NewSource(cfg.Seed))
	}
	pods := make([]tracePod, cfg.Pods)
	for i := range pods {
		size := sizes[(i*7+i/3)%len(sizes)]
		duration := 2 + (i*5)%9
		if rng != nil {
			size = sizes[rng.Intn(len(sizes))]
			duration = 2 + rng.Intn(9)
		}
		arrival := i * arrivalSpan / cfg.Pods
		pod := tracePod{
			Pod: model.Pod{
				ID: fmt.Sprintf("pod-%04d", i),
				// One sharing slot per pod; memory and slots bound together
				// in the dense profiles.
				Slices:    1,
				MemoryMiB: size,
				Tenant:    plan[i%len(plan)],
				Sensitive: i%sensitiveEvery == 0,
			},
			arrival:  arrival,
			duration: duration,
		}
		if cfg.DeadlineTicks > 0 {
			pod.DeadlineMillis = int64(arrival + cfg.DeadlineTicks)
		}
		pods[i] = pod
	}
	return pods
}

func newWorld(cards []model.Card) *world {
	dir := directory.New(cards)
	leases := lease.New()
	return &world{
		dir:         dir,
		exec:        &execute.Executor{Directory: dir, Leases: leases, Recorder: &evaluate.Recorder{}},
		tenantUsage: make(map[string]float64),
		tickUsage:   make(map[int]map[string]float64),
	}
}

// Decision is the result of one full-candidate scan through the replay
// policy. Scanned is len(cards); the latency probe uses it to prove every
// decision examined the configured card count.
type Decision struct {
	Card        model.Card
	Admitted    bool
	DeclaredFit bool
	Scanned     int
}

// Decide scans every card in cards and returns the card the policy would
// choose. It mirrors RunPath's first-fit and scoring rules and is shared by
// the trace and the scale latency probe. Cards are expected in snapshot order.
func Decide(kind string, cards []model.Card, pod model.Pod, gate reconcile.Gate, checker feasibility.Checker, weights scoring.Weights) Decision {
	decision := Decision{Scanned: len(cards)}
	if kind == "declared" {
		for _, card := range cards {
			if card.DeclaredFreeMiB < pod.MemoryMiB || card.FreeSlices() < pod.Slices {
				continue
			}
			decision.DeclaredFit = true
			if card.MeasuredFreeMiB < pod.MemoryMiB {
				continue
			}
			if !decision.Admitted {
				decision.Card = card
				decision.Admitted = true
			}
		}
		return decision
	}
	if kind == "scored" {
		scorer := scoring.Scorer{Weights: weights}
		bestScore := 0.0
		for _, card := range cards {
			if !gate.Check(pod, card).Admit {
				continue
			}
			if !checker.Check(pod, card).Admit {
				continue
			}
			score := scorer.Score(pod, card)
			if !decision.Admitted || score > bestScore {
				decision.Card = card
				decision.Admitted = true
				bestScore = score
			}
		}
		return decision
	}
	for _, card := range cards {
		if !gate.Check(pod, card).Admit {
			continue
		}
		if !checker.Check(pod, card).Admit {
			continue
		}
		if !decision.Admitted {
			decision.Card = card
			decision.Admitted = true
		}
	}
	return decision
}

func try(w *world, kind string, pod tracePod, tick int, cfg Config, weights scoring.Weights) (started, startupFailure bool) {
	snap := w.dir.Snapshot()
	decision := Decide(kind, snap.Cards, pod.Pod, reconcile.Gate{MarginMiB: cfg.GateMarginMiB}, feasibility.Checker{}, weights)
	if !decision.Admitted {
		return false, kind == "declared" && decision.DeclaredFit
	}
	if w.bind(pod, decision.Card, tick) {
		return true, false
	}
	return false, false
}

func (w *world) bind(pod tracePod, card model.Card, tick int) bool {
	l := w.exec.Bind(pod.Pod, model.Placement{Node: card.Node, CardID: card.ID}, int64(tick))
	if l.ID == "" {
		return false
	}
	w.result.Started++
	w.active++
	w.placeTicks = append(w.placeTicks, tick-pod.arrival)
	w.completions = append(w.completions, completion{
		leaseID:  l.ID,
		tick:     tick + pod.duration,
		arrival:  pod.arrival,
		deadline: pod.DeadlineMillis,
	})
	w.tenantUsage[pod.Tenant] += float64(pod.MemoryMiB)
	if w.tickUsage[tick] == nil {
		w.tickUsage[tick] = make(map[string]float64)
	}
	w.tickUsage[tick][pod.Tenant] += float64(pod.MemoryMiB)
	return true
}

func (w *world) complete(tick int, cfg Config) {
	keep := w.completions[:0]
	for _, c := range w.completions {
		if c.tick <= tick {
			w.exec.Complete(c.leaseID, int64(tick))
			w.active--
			w.result.Completed++
			w.jctTicks = append(w.jctTicks, c.tick-c.arrival)
			if c.deadline > 0 && int64(c.tick) <= c.deadline {
				w.deadlineMet++
			}
			continue
		}
		keep = append(keep, c)
	}
	w.completions = keep
}

// sample records the peak fleet-wide occupancy at the end of a tick.
func (w *world) sample() {
	snap := w.dir.Snapshot()
	usedSlices, totalSlices := 0, 0
	usedMem, totalMem := int64(0), int64(0)
	cardsUsed := 0
	for _, card := range snap.Cards {
		usedSlices += card.UsedSlices
		totalSlices += card.SliceCount
		usedMem += card.MemoryMiB - card.DeclaredFreeMiB
		totalMem += card.MemoryMiB
		if card.UsedSlices > 0 {
			cardsUsed++
		}
	}
	if totalSlices > 0 {
		if pct := float64(usedSlices) * 100 / float64(totalSlices); pct > w.result.SliceFillPeakPct {
			w.result.SliceFillPeakPct = pct
		}
	}
	if totalMem > 0 {
		if pct := float64(usedMem) * 100 / float64(totalMem); pct > w.result.MemFillPeakPct {
			w.result.MemFillPeakPct = pct
		}
	}
	if cardsUsed > w.result.CardsUsedPeak {
		w.result.CardsUsedPeak = cardsUsed
	}
	if cardsUsed > 0 && w.active > 0 {
		if per := float64(w.active) / float64(cardsUsed); per > w.result.PodsPerCardPeak {
			w.result.PodsPerCardPeak = per
		}
	}
}

func releaseHold(dir *directory.Directory, tick int, holdMiB int64) {
	dir.SetTime(int64(tick))
	for _, card := range dir.Snapshot().Cards {
		dir.SetMeasured(card.ID, card.MeasuredFreeMiB+holdMiB, card.MeasuredUsedMiB-holdMiB)
	}
}

func percentiles(values []int) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)
	at := func(q float64) float64 {
		return float64(sorted[int(float64(len(sorted)-1)*q)])
	}
	return at(0.5), at(0.95)
}

func fairness(total map[string]float64, byTick map[int]map[string]float64, cfg Config) FairnessResult {
	recent := make(map[string]float64)
	for tick, usage := range byTick {
		if tick < cfg.Ticks-cfg.StaleWindowTicks {
			continue
		}
		for tenant, units := range usage {
			recent[tenant] += units
		}
	}
	tenantTargets := cfg.TenantTargets()
	return FairnessResult{
		StalePP:      deviation(recent, tenantTargets),
		CumulativePP: deviation(total, tenantTargets),
	}
}

func deviation(usage map[string]float64, tenantTargets map[string]float64) float64 {
	total := 0.0
	for _, units := range usage {
		total += units
	}
	if total == 0 {
		return 0
	}
	max := 0.0
	for tenant, target := range tenantTargets {
		share := usage[tenant] / total * 100
		if diff := math.Abs(share - target); diff > max {
			max = diff
		}
	}
	return max
}

// latencyInputs builds a fixed ten-thousand-card view for the benchmark. It is
// not part of the trace result; wall-clock percentiles are not stable on a
// platform whose monotonic clock ticks in milliseconds.
func latencyInputs() ([]model.Card, []model.Pod) {
	cards := make([]model.Card, LatencyCards)
	for i := range cards {
		cards[i] = model.Card{
			ID:               fmt.Sprintf("card-%05d", i),
			Node:             fmt.Sprintf("node-%d", i/8),
			SliceCount:       8,
			MemoryMiB:        cardMemoryMiB,
			DeclaredFreeMiB:  cardMemoryMiB - int64(i%4096),
			MeasuredFreeMiB:  cardMemoryMiB - int64(i%4096),
			MeasuredUsedMiB:  int64(i % 4096),
			SensitiveUsedMiB: int64(i % 1024),
		}
	}
	pods := make([]model.Pod, LatencyTenants)
	for i := range pods {
		pods[i] = model.Pod{
			ID:        fmt.Sprintf("pod-%04d", i),
			Slices:    1,
			MemoryMiB: int64(1024 * (1 + i%8)),
			Tenant:    fmt.Sprintf("tenant-%03d", i),
			Sensitive: i%10 == 0,
		}
	}
	return cards, pods
}
