// Command dense-sensitivity runs the pre-registered light-edge sweep. The
// grid and the criteria live in README.md; this program only produces the raw
// CSV so the run stays mechanical.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scenarios"
)

var (
	cardLevels   = []int{40, 80, 120}
	holdLevels   = []int64{256, 512, 1024}
	marginLevels = []int64{64, 128, 256}
)

var header = []string{
	"cards", "hold_mib", "margin_mib",
	"declared_started", "declared_startup_failures",
	"gate_started", "gate_startup_failures",
	"scored_off_started", "scored_off_startup_failures",
	"scored_off_slice_peak_pct", "scored_off_mem_peak_pct",
	"scored_off_cards_peak", "scored_off_pods_per_card",
	"scored_off_stale_pp", "scored_off_cumulative_pp",
	"scored_on_started", "scored_on_startup_failures",
	"scored_on_slice_peak_pct", "scored_on_mem_peak_pct",
	"scored_on_cards_peak", "scored_on_pods_per_card",
	"scored_on_stale_pp", "scored_on_cumulative_pp",
	"packing_slice_delta_pp", "packing_mem_delta_pp",
}

func main() {
	out := flag.String("out", filepath.Join("experiments", "dense-sensitivity", "data", "dense-sensitivity.csv"), "CSV output path")
	flag.Parse()

	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fail(err)
	}
	file, err := os.Create(*out)
	if err != nil {
		fail(err)
	}
	writer := csv.NewWriter(file)
	if err := writer.Write(header); err != nil {
		fail(err)
	}

	total := len(cardLevels) * len(holdLevels) * len(marginLevels)
	cell := 0
	for _, cards := range cardLevels {
		for _, hold := range holdLevels {
			for _, margin := range marginLevels {
				cell++
				fmt.Fprintf(os.Stderr, "cell %d/%d cards=%d hold=%d margin=%d\n", cell, total, cards, hold, margin)
				if err := writer.Write(runCell(cards, hold, margin)); err != nil {
					fail(err)
				}
			}
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		fail(err)
	}
	if err := file.Close(); err != nil {
		fail(err)
	}
}

// runCell runs one grid cell: the declared-only path, the gate, and the score
// with Packing off and on. Only the three factors vary from the dense profile.
func runCell(cards int, hold, margin int64) []string {
	base := scenarios.DenseConfig(0)
	base.Cards = cards
	base.HiddenHoldMiB = hold
	base.GateMarginMiB = margin

	packed := base
	packed.Weights.Packing = 0.5

	declared, _ := replay.RunPath("declared", base, base.Weights)
	gate, _ := replay.RunPath("gate", base, base.Weights)
	off, offFair := replay.RunPath("scored", base, base.Weights)
	on, onFair := replay.RunPath("scored", packed, packed.Weights)

	return []string{
		strconv.Itoa(cards),
		strconv.FormatInt(hold, 10),
		strconv.FormatInt(margin, 10),
		strconv.Itoa(declared.Started),
		strconv.Itoa(declared.StartupFailures),
		strconv.Itoa(gate.Started),
		strconv.Itoa(gate.StartupFailures),
		strconv.Itoa(off.Started),
		strconv.Itoa(off.StartupFailures),
		formatFloat(off.SliceFillPeakPct),
		formatFloat(off.MemFillPeakPct),
		strconv.Itoa(off.CardsUsedPeak),
		formatFloat(off.PodsPerCardPeak),
		formatFloat(offFair.StalePP),
		formatFloat(offFair.CumulativePP),
		strconv.Itoa(on.Started),
		strconv.Itoa(on.StartupFailures),
		formatFloat(on.SliceFillPeakPct),
		formatFloat(on.MemFillPeakPct),
		strconv.Itoa(on.CardsUsedPeak),
		formatFloat(on.PodsPerCardPeak),
		formatFloat(onFair.StalePP),
		formatFloat(onFair.CumulativePP),
		formatFloat(on.SliceFillPeakPct - off.SliceFillPeakPct),
		formatFloat(on.MemFillPeakPct - off.MemFillPeakPct),
	}
}

func formatFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "dense-sensitivity:", err)
	os.Exit(1)
}
