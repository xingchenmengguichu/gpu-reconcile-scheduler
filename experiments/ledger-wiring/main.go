// Command ledger-wiring runs the pre-registered comparison between arrival
// order FIFO admission and weighted service-ledger tenant ordering.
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

type load struct {
	name  string
	cards int
	pods  int
	hold  int64
}

var loads = []load{
	{name: "light", cards: 80, pods: 500, hold: 256},
	{name: "medium", cards: 40, pods: 1_000, hold: 512},
	{name: "tight", cards: 20, pods: 1_000, hold: 512},
}

var arms = []string{"fifo", "service_ledger"}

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

var (
	podSizes       = []int64{256, 512, 1_024}
	tenantPlan     = []string{"a", "a", "a", "a", "a", "b", "b", "b", "c", "c"}
	tenantWeights  = map[string]float64{"a": 5, "b": 3, "c": 2}
	tenantTargets  = map[string]float64{"a": 50, "b": 30, "c": 20}
	scoringWeights = scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}
)

type tracePod struct {
	model.Pod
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
}

type rawRow struct {
	load           string
	seed           int64
	arm            string
	started        int
	completed      int
	deadlineMisses int
	jctP50         float64
	jctP95         float64
	activeDevPP    float64
}

func main() {
	var outPath, summaryPath string
	flag.StringVar(&outPath, "out", "experiments/ledger-wiring/data/ledger-wiring.csv", "raw CSV output")
	flag.StringVar(&summaryPath, "summary", "experiments/ledger-wiring/data/ledger-wiring-summary.csv", "summary CSV output")
	flag.Parse()
	rows := runMatrix()
	if err := writeRaw(outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writeSummary(summaryPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s and summary to %s\n", len(rows), outPath, summaryPath)
}

func runMatrix() []rawRow {
	rows := make([]rawRow, 0, len(loads)*len(seeds)*len(arms))
	for _, ld := range loads {
		for _, seed := range seeds {
			pods := makePods(ld, seed)
			for _, arm := range arms {
				rows = append(rows, runArm(ld, seed, arm, pods))
			}
		}
	}
	return rows
}

func makePods(ld load, seed int64) []tracePod {
	rng := rand.New(rand.NewSource(seed))
	pods := make([]tracePod, ld.pods)
	for i := range pods {
		size := podSizes[rng.Intn(len(podSizes))]
		duration := 2 + rng.Intn(9)
		arrival := i * arrivalTicks / ld.pods
		pods[i] = tracePod{
			Pod: model.Pod{
				ID:             fmt.Sprintf("pod-%04d", i),
				Slices:         1,
				MemoryMiB:      size,
				Tenant:         tenantPlan[i%len(tenantPlan)],
				Sensitive:      i%sensitiveEvery == 0,
				DeadlineMillis: int64(arrival + deadlineTicks),
			},
			arrival:  arrival,
			duration: duration,
		}
	}
	return pods
}

func initialCards(n int, hold int64) []model.Card {
	cards := make([]model.Card, n)
	for i := range cards {
		cards[i] = model.Card{
			ID:               fmt.Sprintf("card-%02d", i),
			Node:             fmt.Sprintf("node-%d", i/cardsPerNode),
			Form:             model.FormTimeSlice,
			SliceCount:       cardSlices,
			MemoryMiB:        cardMemoryMiB,
			DeclaredFreeMiB:  cardMemoryMiB,
			MeasuredFreeMiB:  cardMemoryMiB - hold,
			MeasuredUsedMiB:  hold,
			MeasuredAtMillis: 0,
		}
	}
	return cards
}

func releaseHold(dir *directory.Directory, tick int, hold int64) {
	dir.SetTime(int64(tick))
	for _, card := range dir.Snapshot().Cards {
		dir.SetMeasured(card.ID, card.MeasuredFreeMiB+hold, card.MeasuredUsedMiB-hold)
	}
}

func runArm(ld load, seed int64, arm string, pods []tracePod) rawRow {
	dir := directory.New(initialCards(ld.cards, ld.hold))
	exec := &execute.Executor{
		Directory: dir,
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}
	gate := reconcile.Gate{MarginMiB: gateMarginMiB}
	checker := feasibility.Checker{}
	service := ledger.NewService(tenantWeights, ledgerHalfLife)

	pending := make([]tracePod, 0, ld.pods)
	next := 0
	completions := make([]completion, 0, ld.pods)
	jctTicks := make([]float64, 0, ld.pods)
	activeMemory := make(map[string]int64)
	activeDevSum := 0.0
	activeTicks := 0
	startedCount := 0
	completed := 0
	deadlineMet := 0

	for tick := 0; tick < ticks; tick++ {
		if tick == hiddenTicks {
			releaseHold(dir, tick, ld.hold)
		}
		keep := completions[:0]
		for _, c := range completions {
			if c.tick <= tick {
				exec.Complete(c.leaseID, int64(tick))
				completed++
				jctTicks = append(jctTicks, float64(c.tick-c.arrival))
				if int64(c.tick) <= c.deadline {
					deadlineMet++
				}
				activeMemory[c.tenant] -= c.memoryMiB
				if activeMemory[c.tenant] <= 0 {
					delete(activeMemory, c.tenant)
				}
				continue
			}
			keep = append(keep, c)
		}
		completions = keep
		for next < len(pods) && pods[next].arrival <= tick {
			pending = append(pending, pods[next])
			next++
		}
		if arm == "service_ledger" {
			service.Decay()
		}
		if len(pending) > 0 {
			retry := make([]tracePod, 0, len(pending))
			tryPod := func(pod tracePod) bool {
				snap := dir.Snapshot()
				decision := replay.Decide("scored", snap.Cards, pod.Pod, gate, checker, scoringWeights)
				if !decision.Admitted {
					return false
				}
				placement := model.Placement{Node: decision.Card.Node, CardID: decision.Card.ID}
				created := exec.Bind(pod.Pod, placement, int64(tick))
				if created.ID == "" {
					return false
				}
				completions = append(completions, completion{
					leaseID: created.ID, tick: tick + pod.duration,
					arrival: pod.arrival, deadline: pod.DeadlineMillis,
					tenant: pod.Tenant, memoryMiB: pod.MemoryMiB,
				})
				startedCount++
				activeMemory[pod.Tenant] += pod.MemoryMiB
				if arm == "service_ledger" {
					service.Observe(pod.Tenant, pod.MemoryMiB)
				}
				return true
			}
			if arm == "fifo" {
				for _, pod := range pending {
					if !tryPod(pod) {
						retry = append(retry, pod)
					}
				}
			} else {
				ordered := service.Order([]string{"a", "b", "c"})
				for _, tenant := range ordered {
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
		if len(activeMemory) > 0 {
			activeDevSum += deviation(activeMemory, tenantTargets)
			activeTicks++
		}
	}
	activeDev := 0.0
	if activeTicks > 0 {
		activeDev = activeDevSum / float64(activeTicks)
	}
	p50, p95 := percentiles(jctTicks)
	deadlinePods := 0
	for _, pod := range pods {
		if pod.DeadlineMillis > 0 {
			deadlinePods++
		}
	}
	return rawRow{
		load:           ld.name,
		seed:           seed,
		arm:            arm,
		started:        startedCount,
		completed:      completed,
		deadlineMisses: deadlinePods - deadlineMet,
		jctP50:         p50,
		jctP95:         p95,
		activeDevPP:    activeDev,
	}
}

func deviation(usage map[string]int64, targets map[string]float64) float64 {
	total := int64(0)
	for _, units := range usage {
		total += units
	}
	if total == 0 {
		return 0
	}
	maxDev := 0.0
	for tenant, target := range targets {
		share := float64(usage[tenant]) * 100 / float64(total)
		if diff := math.Abs(share - target); diff > maxDev {
			maxDev = diff
		}
	}
	return maxDev
}

func percentiles(values []float64) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	at := func(q float64) float64 {
		idx := int(math.Round(float64(len(sorted)-1) * q))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sorted) {
			idx = len(sorted) - 1
		}
		return sorted[idx]
	}
	return at(0.5), at(0.95)
}

var rawHeader = []string{
	"load", "seed", "arm", "started", "completed", "deadline_misses",
	"jct_p50_ticks", "jct_p95_ticks", "active_share_dev_pp",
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
	for _, r := range rows {
		record := []string{
			r.load, strconv.FormatInt(r.seed, 10), r.arm,
			strconv.Itoa(r.started), strconv.Itoa(r.completed),
			strconv.Itoa(r.deadlineMisses),
			formatFloat(r.jctP50), formatFloat(r.jctP95), formatFloat(r.activeDevPP),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

type metric struct {
	name   string
	value  func(rawRow) float64
	better string
}

var metrics = []metric{
	{name: "started", value: func(r rawRow) float64 { return float64(r.started) }, better: "higher"},
	{name: "completed", value: func(r rawRow) float64 { return float64(r.completed) }, better: "higher"},
	{name: "deadline_misses", value: func(r rawRow) float64 { return float64(r.deadlineMisses) }, better: "lower"},
	{name: "jct_p50_ticks", value: func(r rawRow) float64 { return r.jctP50 }, better: "lower"},
	{name: "jct_p95_ticks", value: func(r rawRow) float64 { return r.jctP95 }, better: "lower"},
	{name: "active_share_dev_pp", value: func(r rawRow) float64 { return r.activeDevPP }, better: "lower"},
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
		"load", "arm", "metric", "mean", "ci_low", "ci_high", "direction", "paired_vs_fifo",
	}); err != nil {
		return err
	}
	byKey := make(map[string][]rawRow)
	for _, r := range rows {
		key := r.load + "/" + r.arm
		byKey[key] = append(byKey[key], r)
	}
	for _, ld := range loads {
		baseline := byKey[ld.name+"/fifo"]
		baselineBySeed := make(map[int64]rawRow, len(baseline))
		for _, r := range baseline {
			baselineBySeed[r.seed] = r
		}
		for _, arm := range arms {
			armRows := byKey[ld.name+"/"+arm]
			for _, m := range metrics {
				values := make([]float64, 0, len(armRows))
				for _, r := range armRows {
					values = append(values, m.value(r))
				}
				mean, low, high := summarize(values, ld.name+"/"+arm+"/"+m.name)
				paired := "-"
				if arm != "fifo" {
					better, ties, worse := 0, 0, 0
					for _, r := range armRows {
						base, ok := baselineBySeed[r.seed]
						if !ok {
							continue
						}
						diff := m.value(r) - m.value(base)
						switch {
						case math.Abs(diff) < 1e-9:
							ties++
						case (diff > 0) == (m.better == "higher"):
							better++
						default:
							worse++
						}
					}
					paired = fmt.Sprintf("%d/%d/%d", better, ties, worse)
				}
				direction := "-"
				switch m.better {
				case "higher":
					direction = "higher_is_better"
				case "lower":
					direction = "lower_is_better"
				}
				if err := writer.Write([]string{
					ld.name, arm, m.name, formatFloat(mean), formatFloat(low), formatFloat(high), direction, paired,
				}); err != nil {
					return err
				}
			}
		}
	}
	writer.Flush()
	return writer.Error()
}

func summarize(values []float64, seedKey string) (mean, low, high float64) {
	if len(values) == 0 {
		return 0, 0, 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	mean = sum / float64(len(values))
	h := fnv.New64a()
	_, _ = h.Write([]byte(seedKey))
	rng := rand.New(rand.NewSource(int64(h.Sum64())))
	const resamples = 10_000
	boot := make([]float64, resamples)
	for i := range boot {
		s := 0.0
		for range values {
			s += values[rng.Intn(len(values))]
		}
		boot[i] = s / float64(len(values))
	}
	sort.Float64s(boot)
	at := func(q float64) float64 {
		idx := int(math.Round(float64(len(boot)-1) * q))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(boot) {
			idx = len(boot) - 1
		}
		return boot[idx]
	}
	return mean, at(0.025), at(0.975)
}

func formatFloat(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	return strconv.FormatFloat(v, 'f', 3, 64)
}
