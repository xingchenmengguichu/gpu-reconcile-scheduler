// Package replay runs a deterministic multi-tenant trace through the reference
// core. It compares the declared-only path, the reconciliation gate, and the
// gate plus the score at a larger scale than the small named scenarios. It is a
// simulation, not a cluster or upstream benchmark.
package replay

import (
	"fmt"
	"math"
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

// PathResult is one admission policy's trace result.
type PathResult struct {
	Started          int
	StartupFailures  int
	MedianPlaceTicks float64
	P95PlaceTicks    float64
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
	leaseID string
	tick    int
}

type world struct {
	dir         *directory.Directory
	exec        *execute.Executor
	result      PathResult
	placeTicks  []int
	completions []completion
	tenantUsage map[string]float64
	tickUsage   map[int]map[string]float64
}

// Run executes the deterministic trace and the latency probe.
func Run() Results {
	var results Results
	results.Declared, _ = runPath("declared")
	results.Gate, _ = runPath("gate")
	results.Scored, results.Fairness = runPath("scored")
	return results
}

func initialCards() []model.Card {
	cards := make([]model.Card, Cards)
	for i := range cards {
		cards[i] = model.Card{
			ID:               fmt.Sprintf("card-%02d", i),
			Node:             fmt.Sprintf("node-%d", i/8),
			Form:             model.FormTimeSlice,
			SliceCount:       8,
			MemoryMiB:        cardMemoryMiB,
			DeclaredFreeMiB:  cardMemoryMiB,
			MeasuredFreeMiB:  cardMemoryMiB - HiddenHoldMiB,
			MeasuredUsedMiB:  HiddenHoldMiB,
			MeasuredAtMillis: 0,
		}
	}
	return cards
}

func tracePods() []tracePod {
	sizes := []int64{1024, 2048, 4096, 8192}
	pods := make([]tracePod, Pods)
	for i := range pods {
		size := sizes[(i*7+i/3)%len(sizes)]
		pods[i] = tracePod{
			Pod: model.Pod{
				ID: fmt.Sprintf("pod-%04d", i),
				// One sharing slot per pod; memory is the binding constraint in
				// this trace, so a card can hit the measured limit before its
				// eight slots are full.
				Slices:    1,
				MemoryMiB: size,
				Tenant:    tenantFor(i),
				Sensitive: i%10 == 0,
			},
			arrival:  i / (Pods / 20),
			duration: 2 + (i*5)%9,
		}
	}
	return pods
}

func tenantFor(i int) string {
	switch i % 10 {
	case 0, 1, 2, 3, 4:
		return "tenant-a"
	case 5, 6, 7:
		return "tenant-b"
	default:
		return "tenant-c"
	}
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

func runPath(kind string) (PathResult, FairnessResult) {
	w := newWorld(initialCards())
	pods := tracePods()
	pending := make([]tracePod, 0, Pods)
	next := 0

	for tick := 0; tick < Ticks; tick++ {
		if tick == HiddenTicks {
			releaseHold(w.dir, tick)
		}
		w.complete(tick)
		for next < len(pods) && pods[next].arrival <= tick {
			pending = append(pending, pods[next])
			next++
		}
		retry := make([]tracePod, 0, len(pending))
		for _, pod := range pending {
			started, startupFailure := try(w, kind, pod, tick)
			if started {
				continue
			}
			if startupFailure {
				w.result.StartupFailures++
			}
			retry = append(retry, pod)
		}
		pending = retry
	}

	w.result.MedianPlaceTicks, w.result.P95PlaceTicks = percentiles(w.placeTicks)
	return w.result, fairness(w.tenantUsage, w.tickUsage)
}

func try(w *world, kind string, pod tracePod, tick int) (started, startupFailure bool) {
	snap := w.dir.Snapshot()
	if kind == "declared" {
		declaredFit := false
		for _, card := range snap.Cards {
			if card.DeclaredFreeMiB < pod.MemoryMiB || card.FreeSlices() < pod.Slices {
				continue
			}
			declaredFit = true
			if card.MeasuredFreeMiB < pod.MemoryMiB {
				continue
			}
			if w.bind(pod, card, tick) {
				return true, false
			}
		}
		return false, declaredFit
	}

	gate := reconcile.Gate{MarginMiB: 512}
	checker := feasibility.Checker{}
	candidates := make([]model.Card, 0, len(snap.Cards))
	for _, card := range snap.Cards {
		if !gate.Check(pod.Pod, card).Admit {
			continue
		}
		if !checker.Check(pod.Pod, card).Admit {
			continue
		}
		candidates = append(candidates, card)
	}
	if len(candidates) == 0 {
		return false, false
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	if kind == "scored" {
		scorer := scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}}
		best := candidates[0]
		bestScore := scorer.Score(pod.Pod, best)
		for _, card := range candidates[1:] {
			if score := scorer.Score(pod.Pod, card); score > bestScore {
				best, bestScore = card, score
			}
		}
		candidates = []model.Card{best}
	}
	for _, card := range candidates {
		if w.bind(pod, card, tick) {
			return true, false
		}
	}
	return false, false
}

func (w *world) bind(pod tracePod, card model.Card, tick int) bool {
	l := w.exec.Bind(pod.Pod, model.Placement{Node: card.Node, CardID: card.ID}, int64(tick))
	if l.ID == "" {
		return false
	}
	w.result.Started++
	w.placeTicks = append(w.placeTicks, tick-pod.arrival)
	w.completions = append(w.completions, completion{leaseID: l.ID, tick: tick + pod.duration})
	w.tenantUsage[pod.Tenant] += float64(pod.MemoryMiB)
	if w.tickUsage[tick] == nil {
		w.tickUsage[tick] = make(map[string]float64)
	}
	w.tickUsage[tick][pod.Tenant] += float64(pod.MemoryMiB)
	return true
}

func (w *world) complete(tick int) {
	keep := w.completions[:0]
	for _, c := range w.completions {
		if c.tick <= tick {
			w.exec.Complete(c.leaseID, int64(tick))
			continue
		}
		keep = append(keep, c)
	}
	w.completions = keep
}

func releaseHold(dir *directory.Directory, tick int) {
	dir.SetTime(int64(tick))
	for _, card := range dir.Snapshot().Cards {
		dir.SetMeasured(card.ID, card.MeasuredFreeMiB+HiddenHoldMiB, card.MeasuredUsedMiB-HiddenHoldMiB)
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

var targets = map[string]float64{
	"tenant-a": 50,
	"tenant-b": 30,
	"tenant-c": 20,
}

func fairness(total map[string]float64, byTick map[int]map[string]float64) FairnessResult {
	recent := make(map[string]float64)
	for tick, usage := range byTick {
		if tick < Ticks-StaleWindowTicks {
			continue
		}
		for tenant, units := range usage {
			recent[tenant] += units
		}
	}
	return FairnessResult{
		StalePP:      deviation(recent),
		CumulativePP: deviation(total),
	}
}

func deviation(usage map[string]float64) float64 {
	total := 0.0
	for _, units := range usage {
		total += units
	}
	if total == 0 {
		return 0
	}
	max := 0.0
	for tenant, target := range targets {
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
