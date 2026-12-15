// Command scale-10k runs the pre-registered scale trace and decision-latency
// probe. It reuses pkg/replay for the trace and the same decision primitives
// for the full-scan latency measurement.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	cardMemoryScale = 4_096
	cardsPerNode    = 8
	cardSlices      = 8
	pods            = 1_000
	tenants         = 1_000
	ticks           = 60
	arrivalTicks    = 20
	hiddenHoldMiB   = 512
	hiddenTicks     = 10
	staleWindow     = 20
	sensitiveEvery  = 10
	gateMarginMiB   = 128
	latencySamples  = 500
	latencyWarmup   = 20
	cellTimeout     = 15 * time.Minute
	gridTimeout     = 45 * time.Minute
)

type cell struct {
	cards int
}

var cells = []cell{{cards: 1_000}, {cards: 10_000}}

var latencyPaths = []string{"declared", "gate", "scored"}

var weights = scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}

type traceRow struct {
	cards               int
	pods                int
	cardsPerNode        int
	ticks               int
	arrivalTicks        int
	declaredPath        replay.PathResult
	gatePath            replay.PathResult
	scoredPath          replay.PathResult
	scoredFairness      replay.FairnessResult
	scoredPlaceP50Ticks float64
	scoredPlaceP95Ticks float64
}

type latencyRow struct {
	run            int
	cards          int
	tenants        int
	path           string
	samples        int
	decisionP50NS  float64
	decisionP99NS  float64
	heapAllocBytes uint64
	heapSysBytes   uint64
	goVersion      string
	goos           string
	goarch         string
	cpu            string
}

func main() {
	var outPath, latencyOut string
	var run int
	flag.StringVar(&outPath, "out", "experiments/scale-10k/data/scale-10k.csv", "deterministic trace CSV output")
	flag.StringVar(&latencyOut, "latency-out", "experiments/scale-10k/data/scale-10k-latency.csv", "latency CSV output")
	flag.IntVar(&run, "run", 1, "run label recorded in the latency CSV (1 or 2)")
	flag.Parse()
	if run != 1 && run != 2 {
		fmt.Fprintln(os.Stderr, "scale-10k: -run must be 1 or 2")
		os.Exit(2)
	}

	start := time.Now()
	rows, err := runTrace()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if elapsed := time.Since(start); elapsed > gridTimeout {
		fmt.Fprintf(os.Stderr, "scale-10k: trace grid took %s, over the %s H4 cap: engine not viable at this size\n", elapsed.Round(time.Millisecond), gridTimeout)
		os.Exit(1)
	}
	if err := writeTrace(outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	latencyRows, err := runLatency(run)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := writeLatency(latencyOut, latencyRows); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("run=%d wrote %d trace row(s) to %s and %d latency row(s) to %s in %s\n",
		run, len(rows), outPath, len(latencyRows), latencyOut, time.Since(start).Round(time.Millisecond))
}

func runTrace() ([]traceRow, error) {
	rows := make([]traceRow, 0, len(cells))
	tenancy := make([]string, tenants)
	for i := range tenancy {
		tenancy[i] = fmt.Sprintf("tenant-%03d", i)
	}
	for _, c := range cells {
		cfg := replay.Config{
			Pods:             pods,
			Cards:            c.cards,
			CardsPerNode:     cardsPerNode,
			Ticks:            ticks,
			ArrivalTicks:     arrivalTicks,
			HiddenHoldMiB:    hiddenHoldMiB,
			HiddenTicks:      hiddenTicks,
			StaleWindowTicks: staleWindow,
			CardMemoryMiB:    cardMemoryScale,
			CardSliceCount:   cardSlices,
			PodSizesMiB:      []int64{256, 512, 1024},
			TenantPlan:       tenancy,
			SensitiveEvery:   sensitiveEvery,
			GateMarginMiB:    gateMarginMiB,
			Weights:          weights,
		}
		declared, _, err := runPathWithTimeout("declared", c.cards, cfg)
		if err != nil {
			return nil, err
		}
		gate, _, err := runPathWithTimeout("gate", c.cards, cfg)
		if err != nil {
			return nil, err
		}
		scored, fairness, err := runPathWithTimeout("scored", c.cards, cfg)
		if err != nil {
			return nil, err
		}
		rows = append(rows, traceRow{
			cards:               c.cards,
			pods:                pods,
			cardsPerNode:        cardsPerNode,
			ticks:               ticks,
			arrivalTicks:        arrivalTicks,
			declaredPath:        declared,
			gatePath:            gate,
			scoredPath:          scored,
			scoredFairness:      fairness,
			scoredPlaceP50Ticks: scored.MedianPlaceTicks,
			scoredPlaceP95Ticks: scored.P95PlaceTicks,
		})
	}
	return rows, nil
}

type pathOut struct {
	result   replay.PathResult
	fairness replay.FairnessResult
}

func runPathWithTimeout(kind string, cards int, cfg replay.Config) (replay.PathResult, replay.FairnessResult, error) {
	ch := make(chan pathOut, 1)
	go func() {
		result, fairness := replay.RunPath(kind, cfg, weights)
		ch <- pathOut{result: result, fairness: fairness}
	}()
	select {
	case out := <-ch:
		return out.result, out.fairness, nil
	case <-time.After(cellTimeout):
		return replay.PathResult{}, replay.FairnessResult{}, fmt.Errorf(
			"scale-10k: cell cards=%d path=%s exceeded %s: engine not viable at this size",
			cards, kind, cellTimeout,
		)
	}
}

var traceHeader = []string{
	"cards", "pods", "cards_per_node", "ticks", "arrival_ticks",
	"declared_started", "declared_startup_failures",
	"gate_started", "gate_startup_failures",
	"scored_started", "scored_startup_failures",
	"scored_place_ticks_p50", "scored_place_ticks_p95",
	"scored_slice_peak_pct", "scored_mem_peak_pct",
	"scored_cards_peak", "scored_pods_per_card",
	"scored_stale_pp", "scored_cumulative_pp",
}

func writeTrace(path string, rows []traceRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(traceHeader); err != nil {
		return err
	}
	for _, r := range rows {
		record := []string{
			strconv.Itoa(r.cards), strconv.Itoa(r.pods), strconv.Itoa(r.cardsPerNode),
			strconv.Itoa(r.ticks), strconv.Itoa(r.arrivalTicks),
			strconv.Itoa(r.declaredPath.Started), strconv.Itoa(r.declaredPath.StartupFailures),
			strconv.Itoa(r.gatePath.Started), strconv.Itoa(r.gatePath.StartupFailures),
			strconv.Itoa(r.scoredPath.Started), strconv.Itoa(r.scoredPath.StartupFailures),
			formatFloat(r.scoredPlaceP50Ticks), formatFloat(r.scoredPlaceP95Ticks),
			formatFloat(r.scoredPath.SliceFillPeakPct), formatFloat(r.scoredPath.MemFillPeakPct),
			strconv.Itoa(r.scoredPath.CardsUsedPeak), formatFloat(r.scoredPath.PodsPerCardPeak),
			formatFloat(r.scoredFairness.StalePP), formatFloat(r.scoredFairness.CumulativePP),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

var latencyHeader = []string{
	"run", "cards", "tenants", "path", "samples",
	"decision_p50_ns", "decision_p99_ns",
	"heap_alloc_bytes", "heap_sys_bytes",
	"go_version", "goos", "goarch", "cpu",
}

func writeLatency(path string, rows []latencyRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(latencyHeader); err != nil {
		return err
	}
	for _, r := range rows {
		record := []string{
			strconv.Itoa(r.run), strconv.Itoa(r.cards), strconv.Itoa(r.tenants), r.path,
			strconv.Itoa(r.samples),
			strconv.FormatFloat(r.decisionP50NS, 'f', 0, 64), strconv.FormatFloat(r.decisionP99NS, 'f', 0, 64),
			strconv.FormatUint(r.heapAllocBytes, 10), strconv.FormatUint(r.heapSysBytes, 10),
			r.goVersion, r.goos, r.goarch, r.cpu,
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func runLatency(run int) ([]latencyRow, error) {
	cards := latencyCards()
	pods := latencyPods()
	rows := make([]latencyRow, 0, len(latencyPaths))
	for _, path := range latencyPaths {
		dir := directory.New(cards)
		gate := reconcile.Gate{MarginMiB: gateMarginMiB}
		checker := feasibility.Checker{}
		scanned := 0
		decide := func(pod model.Pod) {
			snap := dir.Snapshot()
			decision := replay.Decide(path, snap.Cards, pod, gate, checker, weights)
			scanned = decision.Scanned
		}
		for i := 0; i < latencyWarmup; i++ {
			decide(pods[i%len(pods)])
		}
		samples := make([]float64, 0, latencySamples)
		for i := 0; i < latencySamples; i++ {
			pod := pods[i%len(pods)]
			start := time.Now()
			decide(pod)
			elapsed := time.Since(start).Nanoseconds()
			if scanned != len(cards) {
				return nil, fmt.Errorf(
					"scale-10k: path=%s sample=%d scanned %d candidates, want %d; run is invalid",
					path, i, scanned, len(cards),
				)
			}
			samples = append(samples, float64(elapsed))
		}
		p50, p99 := percentiles(samples)
		runtime.GC()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		rows = append(rows, latencyRow{
			run:            run,
			cards:          len(cards),
			tenants:        len(pods),
			path:           path,
			samples:        len(samples),
			decisionP50NS:  p50,
			decisionP99NS:  p99,
			heapAllocBytes: mem.Alloc,
			heapSysBytes:   mem.Sys,
			goVersion:      runtime.Version(),
			goos:           runtime.GOOS,
			goarch:         runtime.GOARCH,
			cpu:            cpuModel(),
		})
	}
	return rows, nil
}

func latencyCards() []model.Card {
	cards := make([]model.Card, replay.LatencyCards)
	for i := range cards {
		free := cardMemoryScale - int64(i%cardMemoryScale)
		cards[i] = model.Card{
			ID:               fmt.Sprintf("card-%05d", i),
			Node:             fmt.Sprintf("node-%d", i/cardsPerNode),
			Form:             model.FormTimeSlice,
			SliceCount:       cardSlices,
			MemoryMiB:        cardMemoryScale,
			DeclaredFreeMiB:  free,
			MeasuredFreeMiB:  free,
			MeasuredUsedMiB:  int64(i % cardMemoryScale),
			SensitiveUsedMiB: 0,
			MeasuredAtMillis: 1,
		}
	}
	return cards
}

func latencyPods() []model.Pod {
	sizes := []int64{256, 512, 1024}
	pods := make([]model.Pod, tenants)
	for i := range pods {
		pods[i] = model.Pod{
			ID:        fmt.Sprintf("pod-%04d", i),
			Slices:    1,
			MemoryMiB: sizes[i%len(sizes)],
			Tenant:    fmt.Sprintf("tenant-%03d", i),
			Sensitive: i%sensitiveEvery == 0,
		}
	}
	return pods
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
	return at(0.5), at(0.99)
}

func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}

func cpuModel() string {
	if value := strings.TrimSpace(os.Getenv("PROCESSOR_IDENTIFIER")); value != "" {
		return value
	}
	data, err := os.ReadFile("/proc/cpuinfo")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "model name") {
				if parts := strings.SplitN(line, ":", 2); len(parts) == 2 {
					return strings.TrimSpace(parts[1])
				}
			}
		}
	}
	return "unknown"
}
