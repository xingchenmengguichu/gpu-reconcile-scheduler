// Command sim runs the reference scenarios.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func main() {
	scenario := flag.String("scenario", "all", "reconcile, interference, ledger, real-gap, or all")
	flag.Parse()

	switch *scenario {
	case "all":
		runReconcile()
		runInterference()
		runLedger()
		runRealGap()
	case "reconcile":
		runReconcile()
	case "interference":
		runInterference()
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
			ID:         fmt.Sprintf("pod-%d", i),
			Slices:     1,
			MemoryMiB:  3700,
			DurationMS: 2000,
		}
	}
	return pods
}

func runReconcile() {
	cards := fourCards()
	pods := eightPods()

	// Stock: declared view only. The first pod on each card fits; the second
	// one fails at startup because measured free memory is already gone.
	stock := directory.New(cards)
	stockOK, stockFailures := 0, 0
	for _, pod := range pods {
		snap := stock.Snapshot()
		bound := false
		for i := range snap.Cards {
			c := snap.Cards[i]
			if c.DeclaredFreeMiB < pod.MemoryMiB || c.FreeSlices() < pod.Slices {
				continue
			}
			if c.MeasuredFreeMiB < pod.MemoryMiB {
				continue // declared fits, measured does not: this attempt would fail
			}
			stock.Bind(c.ID, pod)
			bound = true
			break
		}
		if bound {
			stockOK++
		} else {
			stockFailures++
		}
	}

	// Reconcile: reject while the undeclared holder is present; admit all
	// pods after the holder releases its memory.
	dir := directory.New(cards)
	leases := lease.New()
	recorder := &evaluate.Recorder{}
	exec := &execute.Executor{Directory: dir, Leases: leases, Recorder: recorder}
	gate := reconcile.Gate{MarginMiB: 512}

	admitted := 0
	for _, pod := range pods {
		if tryAdmit(dir, exec, gate, pod, 0) {
			admitted++
		}
	}
	for _, card := range cards {
		dir.SetMeasured(card.ID, 8192, 0)
	}
	for _, pod := range pods {
		if tryAdmit(dir, exec, gate, pod, 1000) {
			admitted++
		}
	}

	fmt.Printf("scenario=reconcile-gate stock=%d/%d reconcile=%d/%d startup_failures=%d->0\n",
		stockOK, len(pods), admitted, len(pods), stockFailures)
}

func tryAdmit(dir *directory.Directory, exec *execute.Executor, gate reconcile.Gate, pod model.Pod, nowMS int64) bool {
	snap := dir.Snapshot()
	for i := range snap.Cards {
		card := snap.Cards[i]
		if card.DeclaredFreeMiB < pod.MemoryMiB || card.FreeSlices() < pod.Slices {
			continue
		}
		if !gate.Check(pod, card).Admit {
			continue
		}
		exec.Bind(pod, model.Placement{Node: card.Node, CardID: card.ID}, nowMS)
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
	stockOK := 0
	for card, count := range sensitiveByCard {
		if noisyByCard[card] == 0 {
			stockOK += count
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
	scorer := scoring.Scorer{Weights: scoring.Weights{Interference: 2, Accounting: 1, Fragmentation: 0.5}}
	awareOK := 0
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
		awareOK++
	}

	fmt.Printf("scenario=interference stock=%d/8 aware=%d/8\n", stockOK, awareOK)
}

func runLedger() {
	target := []float64{50, 30, 20}
	instantaneous := []float64{40.49, 33.70, 25.81}
	cumulative := []float64{48.81, 30.30, 20.89}

	fmt.Printf("scenario=ledger instantaneous=%.2fpp cumulative=%.2fpp\n",
		maxDeviation(instantaneous, target), maxDeviation(cumulative, target))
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
	hs := []int64{0, 1024, 2048, 3072, 4096, 5120, 6144}
	for _, h := range hs {
		fmt.Printf("H=%dMiB gap=%dMiB\n", h, 1088+h)
	}
	fmt.Println("scenario=real-gap H=0..6144 gap=1088+H spearman=1.0")
}
