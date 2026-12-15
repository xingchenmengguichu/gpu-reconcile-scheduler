// Command comparison-matrix runs the pre-registered comparison between the
// declared path, the gate path, and the scoring paths. It writes a raw CSV and
// a summary CSV; it does not run upstream schedulers.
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

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

type load struct {
	name   string
	cards  int
	pods   int
	hold   int64
	margin int64
}

var loads = []load{
	{name: "light", cards: 80, pods: 500, hold: 256, margin: 128},
	{name: "medium", cards: 40, pods: 1000, hold: 512, margin: 128},
	{name: "tight", cards: 20, pods: 1000, hold: 512, margin: 128},
}

type arm struct {
	name    string
	kind    string
	weights scoring.Weights
}

var arms = []arm{
	{name: "declared", kind: "declared"},
	{name: "gate", kind: "gate"},
	{name: "gate_scored", kind: "scored", weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0}},
	{name: "gate_scored_packing", kind: "scored", weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}},
}

var seeds = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

type rawRow struct {
	load            string
	seed            int64
	arm             string
	started         int
	startupFailures int
	completed       int
	deadlineMisses  int
	jctP50          float64
	jctP95          float64
	sliceFill       float64
	memFill         float64
	stalePP         float64
	cumulativePP    float64
}

type metric struct {
	name    string
	value   func(rawRow) float64
	better  string // "higher", "lower", or ""
	integer bool
}

var metrics = []metric{
	{name: "started", value: func(r rawRow) float64 { return float64(r.started) }, better: "higher", integer: true},
	{name: "startup_failures", value: func(r rawRow) float64 { return float64(r.startupFailures) }, better: "lower", integer: true},
	{name: "completed", value: func(r rawRow) float64 { return float64(r.completed) }, better: "higher", integer: true},
	{name: "deadline_misses", value: func(r rawRow) float64 { return float64(r.deadlineMisses) }, better: "lower", integer: true},
	{name: "jct_p50_ticks", value: func(r rawRow) float64 { return r.jctP50 }},
	{name: "jct_p95_ticks", value: func(r rawRow) float64 { return r.jctP95 }},
	{name: "slice_fill_peak_pct", value: func(r rawRow) float64 { return r.sliceFill }},
	{name: "mem_fill_peak_pct", value: func(r rawRow) float64 { return r.memFill }},
	{name: "stale_pp", value: func(r rawRow) float64 { return r.stalePP }},
	{name: "cumulative_pp", value: func(r rawRow) float64 { return r.cumulativePP }},
}

func main() {
	var outPath, summaryPath string
	flag.StringVar(&outPath, "out", "experiments/comparison-matrix/data/comparison-matrix.csv", "raw CSV output")
	flag.StringVar(&summaryPath, "summary", "experiments/comparison-matrix/data/comparison-matrix-summary.csv", "summary CSV output")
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
			for _, a := range arms {
				cfg := replay.Config{
					Pods:             ld.pods,
					Cards:            ld.cards,
					CardsPerNode:     8,
					Ticks:            60,
					ArrivalTicks:     20,
					HiddenHoldMiB:    ld.hold,
					HiddenTicks:      10,
					StaleWindowTicks: 20,
					CardMemoryMiB:    4096,
					CardSliceCount:   8,
					PodSizesMiB:      []int64{256, 512, 1024},
					TenantPlan:       []string{"a", "a", "a", "a", "a", "b", "b", "b", "c", "c"},
					SensitiveEvery:   10,
					GateMarginMiB:    ld.margin,
					Weights:          a.weights,
					Seed:             seed,
					DeadlineTicks:    30,
				}
				result, fairness := replay.RunPath(a.kind, cfg, a.weights)
				rows = append(rows, rawRow{
					load:            ld.name,
					seed:            seed,
					arm:             a.name,
					started:         result.Started,
					startupFailures: result.StartupFailures,
					completed:       result.Completed,
					deadlineMisses:  result.DeadlineMisses,
					jctP50:          result.JCTMedianTicks,
					jctP95:          result.JCTP95Ticks,
					sliceFill:       result.SliceFillPeakPct,
					memFill:         result.MemFillPeakPct,
					stalePP:         fairness.StalePP,
					cumulativePP:    fairness.CumulativePP,
				})
			}
		}
	}
	return rows
}

var rawHeader = []string{
	"load", "seed", "arm", "started", "startup_failures", "completed", "deadline_misses",
	"jct_p50_ticks", "jct_p95_ticks", "slice_fill_peak_pct", "mem_fill_peak_pct",
	"stale_pp", "cumulative_pp",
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
			strconv.Itoa(r.started), strconv.Itoa(r.startupFailures),
			strconv.Itoa(r.completed), strconv.Itoa(r.deadlineMisses),
			format(r.jctP50), format(r.jctP95), format(r.sliceFill), format(r.memFill),
			format(r.stalePP), format(r.cumulativePP),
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
		"load", "arm", "metric", "mean", "ci_low", "ci_high", "direction", "paired_vs_declared",
	}); err != nil {
		return err
	}
	type key struct{ load, arm string }
	byKey := make(map[key][]rawRow)
	for _, r := range rows {
		byKey[key{r.load, r.arm}] = append(byKey[key{r.load, r.arm}], r)
	}
	for _, ld := range loads {
		declared := byKey[key{ld.name, "declared"}]
		declaredBySeed := make(map[int64]rawRow, len(declared))
		for _, r := range declared {
			declaredBySeed[r.seed] = r
		}
		for _, a := range arms {
			armRows := byKey[key{ld.name, a.name}]
			for _, m := range metrics {
				values := make([]float64, 0, len(armRows))
				for _, r := range armRows {
					values = append(values, m.value(r))
				}
				mean, low, high := summarize(values, ld.name+"/"+a.name+"/"+m.name)
				paired := "-"
				if m.better != "" && a.name != "declared" {
					better, ties, worse := 0, 0, 0
					for _, r := range armRows {
						d, ok := declaredBySeed[r.seed]
						if !ok {
							continue
						}
						diff := m.value(r) - m.value(d)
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
					ld.name, a.name, m.name, format(mean), format(low), format(high), direction, paired,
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

func format(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	return strconv.FormatFloat(v, 'f', 3, 64)
}
