// Package scenarios runs the deterministic reference scenarios. It is shared
// by the CLI, the MCP server, and the documentation checks so that every
// published number comes from one implementation.
package scenarios

import (
	_ "embed"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/gang"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/ledger"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

//go:embed data/real-gap.csv
var realGapCSV string

// Names lists the scenarios accepted by Run.
func Names() []string {
	return []string{"reconcile", "interference", "reclaim", "ledger", "real-gap", "dense", "preempt", "gang", "trace"}
}

// Run writes the named scenario to w. "all" runs the reference scenarios that
// the README documents; the newer capability demos are named explicitly.
func Run(name string, w io.Writer) error {
	switch name {
	case "all":
		runReconcile(w)
		runInterference(w)
		runReclaim(w)
		runLedger(w)
		if err := runRealGap(w); err != nil {
			return err
		}
		runDense(w)
	case "reconcile":
		runReconcile(w)
	case "interference":
		runInterference(w)
	case "reclaim":
		runReclaim(w)
	case "ledger":
		runLedger(w)
	case "real-gap":
		return runRealGap(w)
	case "dense":
		runDense(w)
	case "preempt":
		runPreempt(w)
	case "gang":
		runGang(w)
	case "trace":
		runTrace(w)
	default:
		return fmt.Errorf("unknown scenario %q", name)
	}
	return nil
}

func fourCards() []model.Card {
	cards := make([]model.Card, 4)
	for i := range cards {
		cards[i] = model.Card{
			ID:               fmt.Sprintf("card-%d", i),
			Node:             "node-0",
			Form:             model.FormTimeSlice,
			SliceCount:       4,
			MemoryMiB:        8192,
			DeclaredFreeMiB:  8192,
			MeasuredFreeMiB:  4096,
			MeasuredUsedMiB:  4096,
			MeasuredAtMillis: 1000,
		}
	}
	return cards
}

func eightPods() []model.Pod {
	pods := make([]model.Pod, 8)
	for i := range pods {
		pods[i] = model.Pod{
			ID:             fmt.Sprintf("pod-%d", i),
			Slices:         1,
			MemoryMiB:      3700,
			DurationMillis: 2000,
		}
	}
	return pods
}

type reconcileRun struct {
	started         int
	startupFailures int
	finalFreeMiB    int64
	finalUsedSlices int
}

func runReconcile(w io.Writer) {
	cards := fourCards()
	pods := eightPods()

	stock := simulateReconcile(cards, pods, false)
	gated := simulateReconcile(cards, pods, true)
	fmt.Fprintf(w, "scenario=reconcile-gate stock_started=%d/%d stock_startup_failures=%d gate_started=%d/%d gate_startup_failures=%d\n",
		stock.started, len(pods), stock.startupFailures,
		gated.started, len(pods), gated.startupFailures)
}

// simulateReconcile runs the same arrival, holder release, and retry schedule
// for both paths. The only difference is where the measured check happens:
// stock binds on the declared view and then performs a measured startup check;
// the gated path checks the gate before binding. A pod that cannot start stays
// pending and is retried once after the holder releases. This isolates the
// admission rule instead of comparing a no-retry baseline with a retry path.
func simulateReconcile(cards []model.Card, pods []model.Pod, useGate bool) reconcileRun {
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}
	cfg := config.Default()
	gate := reconcile.Gate{
		MarginMiB:    cfg.Reconcile.MarginMiB,
		MaxAgeMillis: cfg.Telemetry.MaxAge.Milliseconds(),
	}

	var run reconcileRun
	pending := append([]model.Pod(nil), pods...)
	attempt := func(pods []model.Pod, nowMillis int64) []model.Pod {
		gate.NowMillis = nowMillis
		retry := make([]model.Pod, 0, len(pods))
		for _, pod := range pods {
			started, startupFailure := tryReconcilePod(dir, exec, gate, pod, nowMillis, useGate)
			if started {
				run.started++
				continue
			}
			if startupFailure {
				run.startupFailures++
			}
			retry = append(retry, pod)
		}
		return retry
	}

	pending = attempt(pending, 1000)
	// The holder releases its 4096 MiB after the first pass. Add the memory
	// back instead of resetting the card: the stock path already bound four
	// pods, and both paths must see the same final capacity.
	dir.SetTime(2000)
	for _, card := range dir.Snapshot().Cards {
		dir.SetMeasured(card.ID, card.MeasuredFreeMiB+4096, card.MeasuredUsedMiB-4096)
	}
	attempt(pending, 2000)

	for _, card := range dir.Snapshot().Cards {
		run.finalFreeMiB += card.MeasuredFreeMiB
		run.finalUsedSlices += card.UsedSlices
	}
	return run
}

func tryReconcilePod(dir *directory.Directory, exec *execute.Executor, gate reconcile.Gate, pod model.Pod, nowMillis int64, useGate bool) (started, startupFailure bool) {
	snap := dir.Snapshot()
	declaredFit := false
	for _, card := range snap.Cards {
		if card.DeclaredFreeMiB < pod.MemoryMiB || card.FreeSlices() < pod.Slices {
			continue
		}
		declaredFit = true
		if useGate {
			if decision := gate.Check(pod, card); !decision.Admit {
				exec.Recorder.Rejected()
				exec.Recorder.AddGap(card.GapMiB())
				continue
			}
		} else if card.MeasuredFreeMiB < pod.MemoryMiB {
			// Stock has no pre-bind measured check. The declared fit passes and
			// the measured startup check fails, so the pod is retried later.
			continue
		}
		if lease := exec.Bind(pod, model.Placement{Node: card.Node, CardID: card.ID}, nowMillis); lease.ID != "" {
			return true, false
		}
	}
	if !useGate && declaredFit {
		return false, true
	}
	return false, false
}

func runInterference(w io.Writer) {
	cards := []model.Card{
		{ID: "card-0", Node: "node-0", Form: model.FormTimeSlice, SliceCount: 16, MemoryMiB: 16384, DeclaredFreeMiB: 16384, MeasuredFreeMiB: 16384},
		{ID: "card-1", Node: "node-0", Form: model.FormTimeSlice, SliceCount: 16, MemoryMiB: 16384, DeclaredFreeMiB: 16384, MeasuredFreeMiB: 16384},
	}

	// Stock: first-fit packs both classes onto the first card.
	stock := directory.New(cards)
	sensitiveByCard := map[string]int{}
	noisyByCard := map[string]int{}
	for i := 0; i < 16; i++ {
		pod := model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 1024, Sensitive: i%2 == 0}
		snap := stock.Snapshot()
		var target *model.Card
		for j := range snap.Cards {
			if snap.Cards[j].FreeSlices() >= pod.Slices {
				target = &snap.Cards[j]
				break
			}
		}
		if target == nil {
			continue
		}
		stock.Bind(target.ID, pod)
		if pod.Sensitive {
			sensitiveByCard[target.ID]++
		} else {
			noisyByCard[target.ID]++
		}
	}
	stockSensitiveCompleted := 0
	for card, count := range sensitiveByCard {
		if noisyByCard[card] == 0 {
			stockSensitiveCompleted += count
		}
	}

	// Aware: noisy pods go to card-0, so its measured used memory rises. The
	// scenario isolates the interference term; packing is equal on both cards
	// and the declared-measured gap is zero, so the score difference is the
	// neighbor load under test.
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}
	for i := 1; i < 16; i += 2 {
		pod := model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 1024}
		if lease := exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0); lease.ID == "" {
			continue
		}
	}
	scorer := scoring.Scorer{Weights: scoring.Weights{Interference: 1}}
	awareSensitiveCompleted := 0
	for i := 0; i < 16; i += 2 {
		pod := model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 1024, Sensitive: true}
		snap := dir.Snapshot()
		best := snap.Cards[0]
		bestScore := scorer.Score(pod, best)
		for _, card := range snap.Cards[1:] {
			if score := scorer.Score(pod, card); score > bestScore {
				best, bestScore = card, score
			}
		}
		if lease := exec.Bind(pod, model.Placement{Node: best.Node, CardID: best.ID}, 0); lease.ID != "" && best.ID == "card-1" {
			awareSensitiveCompleted++
		}
	}

	fmt.Fprintf(w, "scenario=interference stock_sensitive=%d/8 aware_sensitive=%d/8\n", stockSensitiveCompleted, awareSensitiveCompleted)
}

func runReclaim(w io.Writer) {
	cards := []model.Card{{
		ID: "card-0", Node: "node-0", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}}
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}

	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048}
	if lease := exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0); lease.ID == "" {
		fmt.Fprintln(w, "scenario=reclaim bind_failed")
		return
	}
	before, _ := dir.Card("card-0")
	activeBefore := 0
	for _, l := range leases.List() {
		if l.State == model.LeaseActive {
			activeBefore++
		}
	}

	reclaimed := exec.Reclaim(10_000, 5_000)
	after, _ := dir.Card("card-0")

	fmt.Fprintf(w, "scenario=reclaim active_before=%d reclaimed=%d free_mib=%d->%d\n",
		activeBefore, len(reclaimed), before.MeasuredFreeMiB, after.MeasuredFreeMiB)
}

func runLedger(w io.Writer) {
	targets := []float64{50, 30, 20}
	demands := [][3]int{
		{10, 6, 4}, {10, 6, 4}, {0, 8, 2}, {0, 8, 2},
		{10, 0, 0}, {10, 0, 0}, {0, 6, 4}, {0, 6, 4},
		{10, 6, 4}, {0, 0, 10}, {10, 6, 4}, {10, 6, 4},
	}
	const slotsPerRound = 10

	instantaneous := ledger.New(targets, false)
	cumulative := ledger.New(targets, true)
	for _, demand := range demands {
		instantaneous.Allocate(demand[:], slotsPerRound)
		cumulative.Allocate(demand[:], slotsPerRound)
	}
	fmt.Fprintf(w, "scenario=ledger instantaneous=%.2fpp cumulative=%.2fpp\n",
		instantaneous.Deviation(), cumulative.Deviation())
}

func runPreempt(w io.Writer) {
	card := model.Card{
		ID: "card-0", Node: "node-0", Form: model.FormTimeSlice,
		SliceCount: 4, UsedSlices: 1, MemoryMiB: 8192,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 1024, MeasuredUsedMiB: 7168,
	}
	pod := model.Pod{ID: "pod-0", Slices: 4, MemoryMiB: 4096, Priority: 5}
	victims := []preempt.Victim{
		{LeaseID: "lease-1", PodID: "pod-1", CardID: "card-0", Priority: 3, RestartCost: 1, MemoryMiB: 1024},
		{LeaseID: "lease-2", PodID: "pod-2", CardID: "card-0", Priority: 2, RestartCost: 5, MemoryMiB: 3072, Slices: 1},
	}
	plan := preempt.Plan(preempt.Request{Pod: pod, Card: card, Victims: victims})
	fmt.Fprintf(w, "scenario=preempt feasible=%t victims=%d order=%s\n",
		plan.Feasible, len(plan.Order), strings.Join(plan.Order, ","))
}

func runGang(w io.Writer) {
	cards := []model.Card{
		{
			ID: "card-0", Node: "node-0", Form: model.FormTimeSlice,
			SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		},
		{
			ID: "card-1", Node: "node-0", Form: model.FormTimeSlice,
			SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		},
	}
	pods := make([]model.Pod, 4)
	for i := range pods {
		pods[i] = model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 2048}
	}
	placements, err := gang.PlanPlacements(
		gang.Request{Pods: pods, Cards: cards}, reconcile.Gate{}, feasibility.Checker{},
	)
	if err != nil {
		fmt.Fprintf(w, "scenario=gang placed=0 rolled_back=0 error=%q\n", err.Error())
		return
	}
	exec := &execute.Executor{
		Directory: directory.New(cards),
		Leases:    lease.New(),
		Recorder:  &evaluate.Recorder{},
	}
	plan, err := gang.Reserve(exec, placements, pods, 0)
	if err != nil {
		fmt.Fprintf(w, "scenario=gang placed=0 rolled_back=%d error=%q\n", len(placements), err.Error())
		return
	}
	rolledBack := 0
	if !gang.Activate(exec, plan.LeaseIDs, 0) {
		gang.Unreserve(exec, plan.LeaseIDs, 0)
		rolledBack = len(plan.LeaseIDs)
	}
	fmt.Fprintf(w, "scenario=gang placed=%d rolled_back=%d\n", len(plan.Placements), rolledBack)
}

func runTrace(w io.Writer) {
	result := replay.Run()
	fmt.Fprintf(w, "trace-replay pods=%d cards=%d declared_started=%d declared_startup_failures=%d gate_started=%d gate_startup_failures=%d scored_started=%d scored_startup_failures=%d\n",
		replay.Pods, replay.Cards,
		result.Declared.Started, result.Declared.StartupFailures,
		result.Gate.Started, result.Gate.StartupFailures,
		result.Scored.Started, result.Scored.StartupFailures)
	fmt.Fprintf(w, "trace-fairness window_ticks=%d stale=%s cumulative=%s\n",
		replay.StaleWindowTicks, formatFairnessPP(result.Fairness.StalePP), formatFairnessPP(result.Fairness.CumulativePP))
}

func formatFairnessPP(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "n/a"
	}
	return fmt.Sprintf("%.2fpp", value)
}

func runRealGap(w io.Writer) error {
	reader := csv.NewReader(strings.NewReader(realGapCSV))
	rows, err := reader.ReadAll()
	if err != nil {
		return fmt.Errorf("real-gap: %w", err)
	}
	if len(rows) < 3 {
		return fmt.Errorf("real-gap: need a header and at least two rows")
	}
	hidden := make([]float64, 0, len(rows)-1)
	gaps := make([]float64, 0, len(rows)-1)
	for i, row := range rows[1:] {
		if len(row) != 2 {
			return fmt.Errorf("real-gap: row %d has %d columns, want 2", i+2, len(row))
		}
		h, err := strconv.ParseFloat(strings.TrimSpace(row[0]), 64)
		if err != nil {
			return fmt.Errorf("real-gap: row %d h_mib: %w", i+2, err)
		}
		gap, err := strconv.ParseFloat(strings.TrimSpace(row[1]), 64)
		if err != nil {
			return fmt.Errorf("real-gap: row %d gap_mib: %w", i+2, err)
		}
		hidden = append(hidden, h)
		gaps = append(gaps, gap)
		fmt.Fprintf(w, "H=%dMiB gap=%dMiB\n", int64(h), int64(gap))
	}
	intercept := gaps[0] - hidden[0]
	fmt.Fprintf(w, "scenario=real-gap H=%d..%d gap=%d+H spearman=%.1f\n",
		int64(hidden[0]), int64(hidden[len(hidden)-1]), int64(intercept), spearman(hidden, gaps))
	return nil
}

func spearman(x, y []float64) float64 {
	if len(x) != len(y) || len(x) < 2 {
		return 0
	}
	rx := ranks(x)
	ry := ranks(y)
	var sum float64
	for i := range rx {
		d := rx[i] - ry[i]
		sum += d * d
	}
	n := float64(len(x))
	return 1 - 6*sum/(n*(n*n-1))
}

func ranks(values []float64) []float64 {
	out := make([]float64, len(values))
	for i := range values {
		rank := 1
		for j := range values {
			if values[j] < values[i] {
				rank++
			}
		}
		out[i] = float64(rank)
	}
	return out
}
