// The dense scenario is the light-edge profile: thousands of small pods
// (one slice, 256-1024 MiB) over many small cards (4 GiB, eight slices) with a
// short undeclared hold. It compares declared-only admission, the gate, and
// the gate plus the score with packing off and on, and reports fleet-wide
// occupancy peaks.
package scenarios

import (
	"fmt"
	"io"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

// DenseConfig returns the fixed light-edge profile. packing is the Packing
// weight; 0 is the baseline.
func DenseConfig(packing float64) replay.Config {
	cfg := replay.DefaultConfig()
	cfg.Pods = 5000
	cfg.Cards = 80
	cfg.CardsPerNode = 4
	cfg.Ticks = 140
	cfg.ArrivalTicks = 40
	cfg.HiddenHoldMiB = 512
	cfg.HiddenTicks = 30
	cfg.StaleWindowTicks = 10
	cfg.CardMemoryMiB = 4096
	cfg.CardSliceCount = 8
	cfg.PodSizesMiB = []int64{256, 512, 1024}
	cfg.SensitiveEvery = 20
	cfg.GateMarginMiB = 128
	cfg.Weights = scoring.Weights{Interference: 1, Gap: 1, Packing: packing}
	return cfg
}

func runDense(w io.Writer) {
	base := DenseConfig(0)
	packed := DenseConfig(0.5)

	declared, _ := replay.RunPath("declared", base, base.Weights)
	gate, _ := replay.RunPath("gate", base, base.Weights)
	off, offFair := replay.RunPath("scored", base, base.Weights)
	on, onFair := replay.RunPath("scored", packed, packed.Weights)

	fmt.Fprintf(w, "scenario=dense pods=%d cards=%d declared_started=%d declared_startup_failures=%d gate_started=%d gate_startup_failures=%d scored_started=%d scored_startup_failures=%d\n",
		base.Pods, base.Cards,
		declared.Started, declared.StartupFailures,
		gate.Started, gate.StartupFailures,
		off.Started, off.StartupFailures)
	fmt.Fprintf(w, "dense-fill packing=off slice_peak=%.1f%% mem_peak=%.1f%% cards_peak=%d pods_per_card=%.1f\n",
		off.SliceFillPeakPct, off.MemFillPeakPct, off.CardsUsedPeak, off.PodsPerCardPeak)
	fmt.Fprintf(w, "dense-fill packing=on slice_peak=%.1f%% mem_peak=%.1f%% cards_peak=%d pods_per_card=%.1f\n",
		on.SliceFillPeakPct, on.MemFillPeakPct, on.CardsUsedPeak, on.PodsPerCardPeak)
	fmt.Fprintf(w, "dense-fairness packing=off stale=%s cumulative=%s\n", formatFairnessPP(offFair.StalePP), formatFairnessPP(offFair.CumulativePP))
	fmt.Fprintf(w, "dense-fairness packing=on stale=%s cumulative=%s\n", formatFairnessPP(onFair.StalePP), formatFairnessPP(onFair.CumulativePP))
}
