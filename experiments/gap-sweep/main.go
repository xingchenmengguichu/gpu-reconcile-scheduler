// Command gap-sweep runs the pre-registered declared-measured gap sweep over
// the declared-only, gate, and gate-plus-scored admission paths. It writes one
// deterministic CSV row per load, gap, and margin cell, aggregated over the
// fixed seed list.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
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
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	cardMemoryMiB  int64 = 4_096
	cardSlices           = 8
	cardsPerNode         = 8
	podSlices            = 1
	ticks                = 60
	arrivalTicks         = 20
	deadlineTicks        = 30
	sensitiveEvery       = 10
)

const (
	armDeclaredOnly = "declared_only"
	armGate         = "gate"
	armGateScored   = "gate_scored"
)

type loadProfile struct {
	name  string
	cards int
	pods  int
}

var loads = []loadProfile{
	{name: "light", cards: 24, pods: 600},
	{name: "medium", cards: 18, pods: 600},
	{name: "tight", cards: 12, pods: 600},
}

var gaps = []int{0, 5, 10, 20, 25}

var margins = []int64{0, 64, 128, 256}

var seeds = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

var podSizes = []int64{256, 512, 1_024}

var tenantPlan = []string{"a", "a", "a", "a", "a", "b", "b", "b", "c", "c"}

var scoringWeights = scoring.Weights{Interference: 1, Gap: 1, Packing: 0}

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

type armStats struct {
	started                int
	attempts               int
	startupFailureAttempts int
	startupFailedPods      int
	unsafeAdmits           int
	marginBandRejects      int
	trueShortfallRejects   int
	sliceRejects           int
	otherRejects           int
	bindFailures           int
	completed              int
	deadlineMisses         int
	waitP50                float64
	waitP95                float64
}

type armAggregate struct {
	started                int
	attempts               int
	startupFailureAttempts int
	startupFailedPods      int
	unsafeAdmits           int
	marginBandRejects      int
	trueShortfallRejects   int
	sliceRejects           int
	otherRejects           int
	completed              int
	deadlineMisses         int
	waitP50Sum             float64
	waitP95Sum             float64
	waitSeeds              int
}

func (a *armAggregate) add(stats armStats) {
	a.started += stats.started
	a.attempts += stats.attempts
	a.startupFailureAttempts += stats.startupFailureAttempts
	a.startupFailedPods += stats.startupFailedPods
	a.unsafeAdmits += stats.unsafeAdmits
	a.marginBandRejects += stats.marginBandRejects
	a.trueShortfallRejects += stats.trueShortfallRejects
	a.sliceRejects += stats.sliceRejects
	a.otherRejects += stats.otherRejects
	a.completed += stats.completed
	a.deadlineMisses += stats.deadlineMisses
	if !math.IsNaN(stats.waitP50) {
		a.waitP50Sum += stats.waitP50
		a.waitP95Sum += stats.waitP95
		a.waitSeeds++
	}
}

func (a armAggregate) waitP50() float64 {
	if a.waitSeeds == 0 {
		return math.NaN()
	}
	return a.waitP50Sum / float64(a.waitSeeds)
}

func (a armAggregate) waitP95() float64 {
	if a.waitSeeds == 0 {
		return math.NaN()
	}
	return a.waitP95Sum / float64(a.waitSeeds)
}

type cellRow struct {
	load       string
	gapPct     int
	hiddenMiB  int64
	marginMiB  int64
	seeds      int
	declared   armAggregate
	gate       armAggregate
	gateScored armAggregate
}

func main() {
	outPath := flag.String("out", "experiments/gap-sweep/data/gap-sweep.csv", "CSV output path")
	flag.Parse()

	rows := runGrid()
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, "gap-sweep:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func runGrid() []cellRow {
	rows := make([]cellRow, 0, len(loads)*len(gaps)*len(margins))
	for _, profile := range loads {
		podsBySeed := make(map[int64][]tracePod, len(seeds))
		for _, seed := range seeds {
			podsBySeed[seed] = makePods(profile, seed)
		}
		for _, gapPct := range gaps {
			hiddenMiB := hiddenMiBForPct(gapPct)
			for _, marginMiB := range margins {
				row := cellRow{
					load:      profile.name,
					gapPct:    gapPct,
					hiddenMiB: hiddenMiB,
					marginMiB: marginMiB,
					seeds:     len(seeds),
				}
				for _, seed := range seeds {
					pods := podsBySeed[seed]
					row.declared.add(runArm(profile, hiddenMiB, marginMiB, seed, armDeclaredOnly, pods))
					row.gate.add(runArm(profile, hiddenMiB, marginMiB, seed, armGate, pods))
					row.gateScored.add(runArm(profile, hiddenMiB, marginMiB, seed, armGateScored, pods))
				}
				rows = append(rows, row)
			}
		}
	}
	return rows
}

func hiddenMiBForPct(pct int) int64 {
	return int64(math.Round(float64(cardMemoryMiB) * float64(pct) / 100))
}

func makePods(profile loadProfile, seed int64) []tracePod {
	rng := rand.New(rand.NewSource(seed))
	pods := make([]tracePod, profile.pods)
	for i := range pods {
		size := podSizes[rng.Intn(len(podSizes))]
		duration := 2 + rng.Intn(9)
		arrival := i * arrivalTicks / profile.pods
		pods[i] = tracePod{
			Pod: model.Pod{
				ID:             fmt.Sprintf("pod-%04d", i),
				Slices:         podSlices,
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

func initialCards(cards int, hiddenMiB int64) []model.Card {
	out := make([]model.Card, cards)
	for i := range out {
		out[i] = model.Card{
			ID:               fmt.Sprintf("card-%02d", i),
			Node:             fmt.Sprintf("node-%d", i/cardsPerNode),
			Form:             model.FormTimeSlice,
			SliceCount:       cardSlices,
			MemoryMiB:        cardMemoryMiB,
			DeclaredFreeMiB:  cardMemoryMiB,
			MeasuredFreeMiB:  cardMemoryMiB - hiddenMiB,
			MeasuredUsedMiB:  hiddenMiB,
			MeasuredAtMillis: 0,
		}
	}
	return out
}

func runArm(profile loadProfile, hiddenMiB, marginMiB int64, seed int64, arm string, pods []tracePod) armStats {
	kind := "declared"
	if arm == armGate {
		kind = "gate"
	} else if arm == armGateScored {
		kind = "scored"
	}

	dir := directory.New(initialCards(profile.cards, hiddenMiB))
	exec := &execute.Executor{
		Directory: dir,
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}
	gate := reconcile.Gate{MarginMiB: marginMiB}
	checker := feasibility.Checker{}

	pending := make([]tracePod, 0, profile.pods)
	next := 0
	completions := make([]completion, 0, profile.pods)
	waitTicks := make([]int, 0, profile.pods)
	failedPods := make(map[string]bool)
	deadlineMet := 0
	stats := armStats{waitP50: math.NaN(), waitP95: math.NaN()}

	for tick := 0; tick < ticks; tick++ {
		keep := completions[:0]
		for _, c := range completions {
			if c.tick <= tick {
				exec.Complete(c.leaseID, int64(tick))
				stats.completed++
				if c.deadline > 0 && int64(c.tick) <= c.deadline {
					deadlineMet++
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

		retry := make([]tracePod, 0, len(pending))
		for _, pod := range pending {
			stats.attempts++
			snap := dir.Snapshot()
			decision := replay.Decide(kind, snap.Cards, pod.Pod, gate, checker, scoringWeights)

			if arm == armDeclaredOnly && declaredFirstFitUnsafe(snap.Cards, pod.Pod) {
				stats.unsafeAdmits++
			}
			if !decision.Admitted {
				if arm == armDeclaredOnly {
					if decision.DeclaredFit {
						stats.startupFailureAttempts++
						failedPods[pod.ID] = true
					}
				} else {
					classifyGateReject(snap.Cards, pod.Pod, marginMiB, &stats)
				}
				retry = append(retry, pod)
				continue
			}

			if arm != armDeclaredOnly && chosenMeasuredShort(snap.Cards, decision.Card.ID, pod.MemoryMiB) {
				stats.unsafeAdmits++
			}
			created := exec.Bind(
				pod.Pod,
				model.Placement{Node: decision.Card.Node, CardID: decision.Card.ID},
				int64(tick),
			)
			if created.ID == "" {
				stats.bindFailures++
				if arm != armDeclaredOnly {
					stats.otherRejects++
				}
				retry = append(retry, pod)
				continue
			}
			stats.started++
			waitTicks = append(waitTicks, tick-pod.arrival)
			completions = append(completions, completion{
				leaseID:  created.ID,
				tick:     tick + pod.duration,
				arrival:  pod.arrival,
				deadline: pod.DeadlineMillis,
			})
		}
		pending = retry
	}

	stats.startupFailedPods = len(failedPods)
	deadlinePods := 0
	for _, pod := range pods {
		if pod.DeadlineMillis > 0 {
			deadlinePods++
		}
	}
	stats.deadlineMisses = deadlinePods - deadlineMet
	stats.waitP50, stats.waitP95 = waitPercentiles(waitTicks)
	return stats
}

// declaredFirstFitUnsafe reports whether the first card satisfying the
// declared-only fit has measured free memory below the pod request. The
// measured startup check blocks that bind; the count records the unsafe
// first-choice exposure on each declared-only attempt.
func declaredFirstFitUnsafe(cards []model.Card, pod model.Pod) bool {
	for _, card := range cards {
		if card.FreeSlices() < pod.Slices || card.DeclaredFreeMiB < pod.MemoryMiB {
			continue
		}
		return card.MeasuredFreeMiB < pod.MemoryMiB
	}
	return false
}

func chosenMeasuredShort(cards []model.Card, cardID string, memoryMiB int64) bool {
	for _, card := range cards {
		if card.ID == cardID {
			return card.MeasuredFreeMiB < memoryMiB
		}
	}
	return false
}

func classifyGateReject(cards []model.Card, pod model.Pod, marginMiB int64, stats *armStats) {
	found := false
	best := int64(-1)
	for _, card := range cards {
		if card.FreeSlices() < pod.Slices {
			continue
		}
		found = true
		if card.MeasuredFreeMiB > best {
			best = card.MeasuredFreeMiB
		}
	}
	switch {
	case !found:
		stats.sliceRejects++
	case best < pod.MemoryMiB:
		stats.trueShortfallRejects++
	case best-marginMiB < pod.MemoryMiB:
		stats.marginBandRejects++
	default:
		stats.otherRejects++
	}
}

func waitPercentiles(values []int) (float64, float64) {
	if len(values) == 0 {
		return math.NaN(), math.NaN()
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)
	at := func(q float64) float64 {
		return float64(sorted[int(float64(len(sorted)-1)*q)])
	}
	return at(0.5), at(0.95)
}

var header = []string{
	"load", "gap_pct", "hidden_mib", "margin_mib", "seeds",
	"declared_only_started", "declared_only_attempts",
	"declared_only_startup_failure_attempts", "declared_only_startup_failed_pods",
	"declared_only_unsafe_admits", "declared_only_completed",
	"declared_only_deadline_misses", "declared_only_wait_p50_ticks",
	"declared_only_wait_p95_ticks", "declared_only_wait_seeds",
	"gate_started", "gate_attempts", "gate_startup_failure_attempts",
	"gate_startup_failed_pods", "gate_unsafe_admits", "gate_margin_band_rejects",
	"gate_true_shortfall_rejects", "gate_slice_rejects", "gate_other_rejects",
	"gate_completed", "gate_deadline_misses", "gate_wait_p50_ticks",
	"gate_wait_p95_ticks", "gate_wait_seeds",
	"gate_scored_started", "gate_scored_attempts",
	"gate_scored_startup_failure_attempts", "gate_scored_startup_failed_pods",
	"gate_scored_unsafe_admits", "gate_scored_margin_band_rejects",
	"gate_scored_true_shortfall_rejects", "gate_scored_slice_rejects",
	"gate_scored_other_rejects", "gate_scored_completed",
	"gate_scored_deadline_misses", "gate_scored_wait_p50_ticks",
	"gate_scored_wait_p95_ticks", "gate_scored_wait_seeds",
	"gate_avoided_failed_binds", "gate_avoided_failed_binds_pct",
	"gate_scored_avoided_failed_binds", "gate_scored_avoided_failed_binds_pct",
}

func writeCSV(path string, rows []cellRow) error {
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
	for _, row := range rows {
		if err := writer.Write(rowRecord(row)); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func rowRecord(row cellRow) []string {
	declaredFailures := row.declared.startupFailureAttempts
	gateAvoided := declaredFailures - row.gate.startupFailureAttempts
	gateAvoidedPct := ratioPercent(gateAvoided, declaredFailures)
	gateScoredAvoided := declaredFailures - row.gateScored.startupFailureAttempts
	gateScoredAvoidedPct := ratioPercent(gateScoredAvoided, declaredFailures)

	record := []string{
		row.load,
		strconv.Itoa(row.gapPct),
		strconv.FormatInt(row.hiddenMiB, 10),
		strconv.FormatInt(row.marginMiB, 10),
		strconv.Itoa(row.seeds),
		strconv.Itoa(row.declared.started),
		strconv.Itoa(row.declared.attempts),
		strconv.Itoa(row.declared.startupFailureAttempts),
		strconv.Itoa(row.declared.startupFailedPods),
		strconv.Itoa(row.declared.unsafeAdmits),
		strconv.Itoa(row.declared.completed),
		strconv.Itoa(row.declared.deadlineMisses),
		formatFloat(row.declared.waitP50()),
		formatFloat(row.declared.waitP95()),
		strconv.Itoa(row.declared.waitSeeds),
		strconv.Itoa(row.gate.started),
		strconv.Itoa(row.gate.attempts),
		strconv.Itoa(row.gate.startupFailureAttempts),
		strconv.Itoa(row.gate.startupFailedPods),
		strconv.Itoa(row.gate.unsafeAdmits),
		strconv.Itoa(row.gate.marginBandRejects),
		strconv.Itoa(row.gate.trueShortfallRejects),
		strconv.Itoa(row.gate.sliceRejects),
		strconv.Itoa(row.gate.otherRejects),
		strconv.Itoa(row.gate.completed),
		strconv.Itoa(row.gate.deadlineMisses),
		formatFloat(row.gate.waitP50()),
		formatFloat(row.gate.waitP95()),
		strconv.Itoa(row.gate.waitSeeds),
		strconv.Itoa(row.gateScored.started),
		strconv.Itoa(row.gateScored.attempts),
		strconv.Itoa(row.gateScored.startupFailureAttempts),
		strconv.Itoa(row.gateScored.startupFailedPods),
		strconv.Itoa(row.gateScored.unsafeAdmits),
		strconv.Itoa(row.gateScored.marginBandRejects),
		strconv.Itoa(row.gateScored.trueShortfallRejects),
		strconv.Itoa(row.gateScored.sliceRejects),
		strconv.Itoa(row.gateScored.otherRejects),
		strconv.Itoa(row.gateScored.completed),
		strconv.Itoa(row.gateScored.deadlineMisses),
		formatFloat(row.gateScored.waitP50()),
		formatFloat(row.gateScored.waitP95()),
		strconv.Itoa(row.gateScored.waitSeeds),
		strconv.Itoa(gateAvoided),
		formatFloat(gateAvoidedPct),
		strconv.Itoa(gateScoredAvoided),
		formatFloat(gateScoredAvoidedPct),
	}
	return record
}

func ratioPercent(numerator, denominator int) float64 {
	if denominator == 0 {
		return math.NaN()
	}
	return float64(numerator) * 100 / float64(denominator)
}

func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}
