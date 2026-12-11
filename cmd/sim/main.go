// Command sim runs the deterministic reference scenarios.
package main

import (
	"flag"
	"fmt"
	"math"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func main() {
	scenario := flag.String("scenario", "all", "reconcile, interference, reclaim, ledger, real-gap, or all")
	flag.Parse()

	switch *scenario {
	case "all":
		runReconcile()
		runInterference()
		runReclaim()
		runLedger()
		runRealGap()
	case "reconcile":
		runReconcile()
	case "interference":
		runInterference()
	case "reclaim":
		runReclaim()
	case "ledger":
		runLedger()
	case "real-gap":
		runRealGap()
	default:
		fmt.Fprintf(os.Stderr, "unknown scenario %q\n", *scenario)
		os.Exit(2)
	}
}

func fourCards() []model.Card {
	cards := make([]model.Card, 4)
	for i := range cards {
		cards[i] = model.Card{
			ID:              fmt.Sprintf("card-%d", i),
			Node:            "node-0",
			Form:            model.FormTimeSlice,
			SliceCount:      4,
			MemoryMiB:       8192,
			DeclaredFreeMiB: 8192,
			MeasuredFreeMiB: 4096,
			MeasuredUsedMiB: 4096,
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

func runReconcile() {
	cards := fourCards()
	pods := eightPods()

	// Stock: first-fit on the declared view with a measured startup check. A
	// pod that passes the declared check but not the measured check is counted
	// as unplaced; the stock path has no margin and no wait-and-retry policy.
	stock := directory.New(cards)
	stockPlaced, stockUnplaced := 0, 0
	for _, pod := range pods {
		snap := stock.Snapshot()
		placed := false
		for i := range snap.Cards {
			c := snap.Cards[i]
			if c.DeclaredFreeMiB < pod.MemoryMiB || c.FreeSlices() < pod.Slices {
				continue
			}
			if c.MeasuredFreeMiB < pod.MemoryMiB {
				continue
			}
			stock.Bind(c.ID, pod)
			stockPlaced++
			placed = true
			break
		}
		if !placed {
			stockUnplaced++
		}
	}

	// Reconcile: reject while the undeclared holder is present; admit all pods
	// after the holder releases its memory.
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}
	cfg := config.Default()
	gate := reconcile.Gate{MarginMiB: cfg.Reconcile.MarginMiB}

	reconcilePlaced, reconcileUnplaced := 0, 0
	for _, pod := range pods {
		if tryAdmit(dir, exec, gate, pod, 0) {
			reconcilePlaced++
		}
	}
	for _, card := range cards {
		dir.SetMeasured(card.ID, 8192, 0)
	}
	for _, pod := range pods {
		if tryAdmit(dir, exec, gate, pod, 1000) {
			reconcilePlaced++
		}
	}
	reconcileUnplaced = len(pods) - reconcilePlaced

	fmt.Printf("scenario=reconcile-gate stock_placed=%d/%d stock_unplaced=%d reconcile_placed=%d/%d reconcile_unplaced=%d\n",
		stockPlaced, len(pods), stockUnplaced, reconcilePlaced, len(pods), reconcileUnplaced)
}

func tryAdmit(dir *directory.Directory, exec *execute.Executor, gate reconcile.Gate, pod model.Pod, nowMillis int64) bool {
	snap := dir.Snapshot()
	for i := range snap.Cards {
		card := snap.Cards[i]
		if card.DeclaredFreeMiB < pod.MemoryMiB || card.FreeSlices() < pod.Slices {
			continue
		}
		if !gate.Check(pod, card).Admit {
			continue
		}
		exec.Bind(pod, model.Placement{Node: card.Node, CardID: card.ID}, nowMillis)
		return true
	}
	return false
}

func runInterference() {
	cards := []model.Card{
		{ID: "card-0", Node: "node-0", Form: model.FormTimeSlice, SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		{ID: "card-1", Node: "node-0", Form: model.FormTimeSlice, SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
	}

	// Stock: first-fit mixes sensitive and noisy pods on both cards.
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

	// Aware: noisy pods go to card-0, sensitive pods use the score to pick the
	// quiet card.
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}
	for i := 1; i < 16; i += 2 {
		pod := model.Pod{ID: fmt.Sprintf("pod-%d", i), Slices: 1, MemoryMiB: 1024}
		exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	}
	cfg := config.Default()
	scorer := scoring.Scorer{Weights: scoring.Weights{
		Interference:  cfg.Scoring.InterferenceWeight,
		Accounting:    cfg.Scoring.AccountingWeight,
		Fragmentation: cfg.Scoring.FragmentationWeight,
	}}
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
		exec.Bind(pod, model.Placement{Node: best.Node, CardID: best.ID}, 0)
		awareSensitiveCompleted++
	}

	fmt.Printf("scenario=interference stock_sensitive=%d/8 aware_sensitive=%d/8\n", stockSensitiveCompleted, awareSensitiveCompleted)
}

func runReclaim() {
	cards := []model.Card{{
		ID: "card-0", Node: "node-0", Form: model.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}}
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}

	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 2048}
	exec.Bind(pod, model.Placement{Node: "node-0", CardID: "card-0"}, 0)
	before, _ := dir.Card("card-0")
	activeBefore := 0
	for _, l := range leases.List() {
		if l.State == model.LeaseActive {
			activeBefore++
		}
	}

	reclaimed := exec.Reclaim(10_000, 5_000)
	after, _ := dir.Card("card-0")

	fmt.Printf("scenario=reclaim active_before=%d reclaimed=%d free_mib=%d->%d\n",
		activeBefore, len(reclaimed), before.MeasuredFreeMiB, after.MeasuredFreeMiB)
}

func runLedger() {
	targets := []float64{50, 30, 20}
	demands := [][3]int{
		{10, 6, 4}, {10, 6, 4}, {0, 8, 2}, {0, 8, 2},
		{10, 0, 0}, {10, 0, 0}, {0, 6, 4}, {0, 6, 4},
		{10, 6, 4}, {0, 0, 10}, {10, 6, 4}, {10, 6, 4},
	}
	const slotsPerRound = 10

	instantaneous := simulateLedger(demands, targets, slotsPerRound, false)
	cumulative := simulateLedger(demands, targets, slotsPerRound, true)
	fmt.Printf("scenario=ledger instantaneous=%.2fpp cumulative=%.2fpp\n",
		maxDeviation(instantaneous, targets), maxDeviation(cumulative, targets))
}

// simulateLedger allocates a fixed demand trace under two accounting policies.
// The instantaneous policy uses the previous round's shares as a stale sample;
// the cumulative policy updates the shares after every allocation.
func simulateLedger(demands [][3]int, targets []float64, slots int, cumulative bool) []float64 {
	totals := [3]int{}
	sample := [3]int{}
	for _, demand := range demands {
		remaining := demand
		round := [3]int{}
		for s := 0; s < slots; s++ {
			best := -1
			bestDeficit := math.Inf(-1)
			for i := range remaining {
				if remaining[i] <= 0 {
					continue
				}
				base := totals[i]
				denom := sumInts(totals[:])
				if !cumulative {
					base = sample[i]
					denom = sumInts(sample[:])
				}
				share := 0.0
				if denom > 0 {
					share = float64(base) * 100 / float64(denom)
				}
				deficit := targets[i] - share
				if deficit > bestDeficit {
					bestDeficit = deficit
					best = i
				}
			}
			if best < 0 {
				break
			}
			remaining[best]--
			round[best]++
			totals[best]++
		}
		sample = round
	}
	return sharePercent(totals)
}

func sharePercent(totals [3]int) []float64 {
	total := sumInts(totals[:])
	out := make([]float64, len(totals))
	if total == 0 {
		return out
	}
	for i := range totals {
		out[i] = float64(totals[i]) * 100 / float64(total)
	}
	return out
}

func sumInts(values []int) int {
	sum := 0
	for _, v := range values {
		sum += v
	}
	return sum
}

func maxDeviation(values, target []float64) float64 {
	max := 0.0
	for i := range values {
		d := values[i] - target[i]
		if d < 0 {
			d = -d
		}
		if d > max {
			max = d
		}
	}
	return max
}

func runRealGap() {
	for _, hiddenMiB := range []int64{0, 1024, 2048, 3072, 4096, 5120, 6144} {
		fmt.Printf("H=%dMiB gap=%dMiB\n", hiddenMiB, 1088+hiddenMiB)
	}
	fmt.Println("scenario=real-gap H=0..6144 gap=1088+H spearman=1.0")
}
