// Command gate-sensitivity runs two pre-registered sensitivity grids:
//
//  1. a measured staleness and opt-in declared-freshness grid over sample age,
//     max-age threshold, gap, margin, and noise, using reconcile.Gate.Check;
//  2. a scoring-weight grid over the deterministic replay workload, using
//     replay.RunPath("scored", ...).
//
// It writes deterministic CSVs; the hypotheses and criteria live in README.md.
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
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	trialsPerSeed     = 500
	cardMemoryMiB     = int64(4096)
	cardSliceCount    = 8
	decisionNowMillis = int64(100_000)

	measuredFreshAgeMillis         = int64(500)
	declaredMeasuredMaxAgeMillis   = int64(10_000)
	offExpiredSampleAgeMillis      = int64(30_001)
	minimumRequestMemoryMiB        = int64(256)
	declaredMeasuredFreshTimestamp = int64(99_500)
)

var (
	seeds = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

	noiseLevels = []int{0, 64}

	measuredMaxAgeLevels = []int64{0, 1_000, 5_000, 10_000, 30_000}
	declaredMaxAgeLevels = []int64{1_000, 5_000, 10_000, 30_000}

	measuredAgeCases = []string{"fresh", "boundary", "expired", "future", "stale_flag"}
	declaredAgeCases = []string{"fresh", "boundary", "expired", "future", "missing"}

	gapPercentLevels = []int{0, 5, 10, 20}
	marginLevels     = []int64{0, 64, 128, 256}

	weightLoads = []loadDefinition{
		{name: "light", cards: 80, pods: 500, hiddenHoldMiB: 256},
		{name: "medium", cards: 40, pods: 1_000, hiddenHoldMiB: 512},
		{name: "tight", cards: 20, pods: 1_000, hiddenHoldMiB: 512},
	}

	weightDefinitions = []weightDefinition{
		{name: "base", weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0}},
		{name: "interference_only", weights: scoring.Weights{Interference: 1, Gap: 0, Packing: 0}},
		{name: "gap_only", weights: scoring.Weights{Interference: 0, Gap: 1, Packing: 0}},
		{name: "packing_only", weights: scoring.Weights{Interference: 0, Gap: 0, Packing: 1}},
		{name: "balanced", weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}},
		{name: "interference_heavy", weights: scoring.Weights{Interference: 2, Gap: 1, Packing: 0.5}},
		{name: "gap_zero", weights: scoring.Weights{Interference: 1, Gap: 0, Packing: 0.5}},
		{name: "gap_two", weights: scoring.Weights{Interference: 1, Gap: 2, Packing: 0.5}},
		{name: "packing_heavy", weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 2}},
	}
)

const (
	checkModeMeasured      = "measured"
	checkModeDeclaredOptIn = "declared_opt_in"
)

type stalenessKey struct {
	checkMode            string
	noiseSigmaMiB        int
	maxAgeMillis         int64
	declaredMaxAgeMillis int64
	ageCase              string
	gapPercent           int
	marginMiB            int64
}

type stalenessCounts struct {
	trials                   int
	unsafe                   int
	marginBand               int
	safe                     int
	falseAdmit               int
	marginBandReject         int
	marginBandAccept         int
	trueShortfallReject      int
	falseReject              int
	staleTrials              int
	staleAccept              int
	oldSampleAccept          int
	staleTelemetryRejects    int
	declaredStaleRejects     int
	measuredShortfallRejects int
	accepted                 int
}

type stalenessRow struct {
	checkMode                string
	noiseSigmaMiB            int
	maxAgeMillis             int64
	declaredMaxAgeMillis     int64
	ageCase                  string
	gapPercent               int
	gapMiB                   int64
	marginMiB                int64
	seeds                    int
	trials                   int
	unsafe                   int
	marginBand               int
	safe                     int
	falseAdmit               int
	marginBandReject         int
	marginBandAccept         int
	trueShortfallReject      int
	falseReject              int
	staleTrials              int
	staleAccept              int
	oldSampleAccept          int
	staleTelemetryRejects    int
	declaredStaleRejects     int
	measuredShortfallRejects int
	accepted                 int
}

type loadDefinition struct {
	name          string
	cards         int
	pods          int
	hiddenHoldMiB int64
}

type weightDefinition struct {
	name    string
	weights scoring.Weights
}

type weightRow struct {
	load               string
	seed               int64
	weightSet          string
	interferenceWeight float64
	gapWeight          float64
	packingWeight      float64
	started            int
	startupFailures    int
	completed          int
	deadlineMisses     int
	jctP50Ticks        float64
	jctP95Ticks        float64
	sliceFillPeakPct   float64
	memoryFillPeakPct  float64
	cardsUsedPeak      int
	podsPerCardPeak    float64
}

var stalenessHeader = []string{
	"check_mode", "noise_sigma_mib", "max_age_millis", "declared_max_age_millis",
	"age_case", "gap_percent", "gap_mib", "margin_mib", "seeds", "trials",
	"unsafe", "margin_band", "safe",
	"false_admit", "margin_band_reject", "margin_band_accept",
	"true_shortfall_reject", "false_reject",
	"stale_trials", "stale_accept", "old_sample_accept",
	"stale_telemetry_rejects", "declared_stale_rejects", "measured_shortfall_rejects",
	"accepted",
	"false_admit_rate", "margin_band_reject_rate", "margin_band_accept_rate",
	"true_shortfall_reject_rate", "false_reject_rate", "stale_accept_rate", "accept_rate",
}

var weightHeader = []string{
	"load", "seed", "weight_set",
	"interference_weight", "gap_weight", "packing_weight",
	"started", "startup_failures", "completed", "deadline_misses",
	"jct_p50_ticks", "jct_p95_ticks", "slice_fill_peak_pct", "mem_fill_peak_pct",
	"cards_used_peak", "pods_per_card_peak",
}

func main() {
	outPath := flag.String("out", "experiments/gate-sensitivity/data/gate-sensitivity.csv", "staleness and declared-freshness CSV output")
	weightOutPath := flag.String("weight-out", "experiments/gate-sensitivity/data/weight-sensitivity.csv", "scoring-weight CSV output")
	flag.Parse()

	stalenessRows, err := runStalenessExperiment()
	if err != nil {
		fail(err)
	}
	if err := writeStalenessCSV(*outPath, stalenessRows); err != nil {
		fail(err)
	}

	weightRows, err := runWeightExperiment()
	if err != nil {
		fail(err)
	}
	if err := writeWeightCSV(*weightOutPath, weightRows); err != nil {
		fail(err)
	}

	fmt.Printf("wrote %d rows to %s and %d rows to %s\n", len(stalenessRows), *outPath, len(weightRows), *weightOutPath)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gate-sensitivity:", err)
	os.Exit(1)
}

func runStalenessExperiment() ([]stalenessRow, error) {
	countsByKey := make(map[stalenessKey]*stalenessCounts)
	for _, sigma := range noiseLevels {
		for _, seed := range seeds {
			randomSource := rand.New(rand.NewSource(seedFor(sigma, seed)))
			for trial := 0; trial < trialsPerSeed; trial++ {
				trueFree := int64(randomSource.Intn(int(cardMemoryMiB) + 1))
				request := minimumRequestMemoryMiB + int64(randomSource.Intn(int(cardMemoryMiB-minimumRequestMemoryMiB)+1))
				noise := randomSource.NormFloat64() * float64(sigma)
				measured := clampMemory(int64(math.Round(float64(trueFree) + noise)))
				pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: request}

				for _, maxAge := range measuredMaxAgeLevels {
					for _, ageCase := range measuredAgeCases {
						measuredAt, staleFlag := measuredSampleTimestamp(maxAge, ageCase)
						for _, gapPercent := range gapPercentLevels {
							card := sampleCard(measured, measuredAt, staleFlag, 0, gapPercent)
							for _, margin := range marginLevels {
								gate := reconcile.Gate{
									MarginMiB:    margin,
									MaxAgeMillis: maxAge,
									NowMillis:    decisionNowMillis,
								}
								key := stalenessKey{
									checkMode:     checkModeMeasured,
									noiseSigmaMiB: sigma,
									maxAgeMillis:  maxAge,
									ageCase:       ageCase,
									gapPercent:    gapPercent,
									marginMiB:     margin,
								}
								recordDecision(countsByKey, key, gate.Check(pod, card), trueFree, request, margin)
							}
						}
					}
				}

				for _, declaredMaxAge := range declaredMaxAgeLevels {
					for _, ageCase := range declaredAgeCases {
						declaredAt := declaredSampleTimestamp(declaredMaxAge, ageCase)
						for _, gapPercent := range gapPercentLevels {
							card := sampleCard(measured, declaredMeasuredFreshTimestamp, false, declaredAt, gapPercent)
							for _, margin := range marginLevels {
								gate := reconcile.Gate{
									MarginMiB:            margin,
									MaxAgeMillis:         declaredMeasuredMaxAgeMillis,
									DeclaredMaxAgeMillis: declaredMaxAge,
									NowMillis:            decisionNowMillis,
								}
								key := stalenessKey{
									checkMode:            checkModeDeclaredOptIn,
									noiseSigmaMiB:        sigma,
									maxAgeMillis:         declaredMeasuredMaxAgeMillis,
									declaredMaxAgeMillis: declaredMaxAge,
									ageCase:              ageCase,
									gapPercent:           gapPercent,
									marginMiB:            margin,
								}
								recordDecision(countsByKey, key, gate.Check(pod, card), trueFree, request, margin)
							}
						}
					}
				}
			}
		}
	}
	return orderedStalenessRows(countsByKey)
}

func recordDecision(
	countsByKey map[stalenessKey]*stalenessCounts,
	key stalenessKey,
	decision model.Decision,
	trueFree int64,
	request int64,
	marginMiB int64,
) {
	counts := countsByKey[key]
	if counts == nil {
		counts = &stalenessCounts{}
		countsByKey[key] = counts
	}
	counts.trials++
	if counts.trials > trialsPerSeed*len(seeds) {
		panic("gate-sensitivity: too many trials in one cell")
	}
	switch {
	case trueFree < request:
		counts.unsafe++
		if decision.Admit {
			counts.falseAdmit++
		} else {
			counts.trueShortfallReject++
		}
	case trueFree < request+marginMiB:
		counts.marginBand++
		if decision.Admit {
			counts.marginBandAccept++
		} else {
			counts.marginBandReject++
		}
	default:
		counts.safe++
		if !decision.Admit {
			counts.falseReject++
		}
	}
	if decision.Admit {
		counts.accepted++
	}
	if requiresFreshRejection(key) {
		counts.staleTrials++
		if decision.Admit {
			counts.staleAccept++
		}
	}
	if key.checkMode == checkModeMeasured && key.ageCase == "expired" && key.maxAgeMillis == 0 && decision.Admit {
		counts.oldSampleAccept++
	}
	switch decision.Reason {
	case reconcile.ReasonStale:
		counts.staleTelemetryRejects++
	case reconcile.ReasonDeclaredStale:
		counts.declaredStaleRejects++
	case reconcile.ReasonMeasuredShortfall:
		counts.measuredShortfallRejects++
	}
}

func requiresFreshRejection(key stalenessKey) bool {
	if key.checkMode == checkModeDeclaredOptIn {
		return key.ageCase == "expired" || key.ageCase == "future" || key.ageCase == "missing"
	}
	if key.ageCase == "future" || key.ageCase == "stale_flag" {
		return true
	}
	return key.ageCase == "expired" && key.maxAgeMillis > 0
}

func measuredSampleTimestamp(maxAgeMillis int64, ageCase string) (int64, bool) {
	freshAge := measuredFreshAgeMillis
	if maxAgeMillis > 0 {
		freshAge = maxAgeMillis / 2
	}
	switch ageCase {
	case "fresh":
		return decisionNowMillis - freshAge, false
	case "boundary":
		if maxAgeMillis > 0 {
			return decisionNowMillis - maxAgeMillis, false
		}
		return decisionNowMillis, false
	case "expired":
		if maxAgeMillis > 0 {
			return decisionNowMillis - maxAgeMillis - 1, false
		}
		return decisionNowMillis - offExpiredSampleAgeMillis, false
	case "future":
		return decisionNowMillis + 1, false
	case "stale_flag":
		return decisionNowMillis - freshAge, true
	default:
		panic("gate-sensitivity: unknown measured age case " + ageCase)
	}
}

func declaredSampleTimestamp(declaredMaxAgeMillis int64, ageCase string) int64 {
	switch ageCase {
	case "fresh":
		return decisionNowMillis - declaredMaxAgeMillis/2
	case "boundary":
		return decisionNowMillis - declaredMaxAgeMillis
	case "expired":
		return decisionNowMillis - declaredMaxAgeMillis - 1
	case "future":
		return decisionNowMillis + 1
	case "missing":
		return 0
	default:
		panic("gate-sensitivity: unknown declared age case " + ageCase)
	}
}

func sampleCard(measured int64, measuredAt int64, stale bool, declaredAt int64, gapPercent int) model.Card {
	gapMiB := int64(gapPercent) * cardMemoryMiB / 100
	declaredFree := measured + gapMiB
	if declaredFree > cardMemoryMiB {
		declaredFree = cardMemoryMiB
	}
	return model.Card{
		ID:                      "card-1",
		Node:                    "node-a",
		SliceCount:              cardSliceCount,
		MemoryMiB:               cardMemoryMiB,
		DeclaredFreeMiB:         declaredFree,
		DeclaredSampledAtMillis: declaredAt,
		MeasuredFreeMiB:         measured,
		MeasuredUsedMiB:         cardMemoryMiB - measured,
		MeasuredAtMillis:        measuredAt,
		Stale:                   stale,
	}
}

func clampMemory(value int64) int64 {
	if value < 0 {
		return 0
	}
	if value > cardMemoryMiB {
		return cardMemoryMiB
	}
	return value
}

func orderedStalenessRows(countsByKey map[stalenessKey]*stalenessCounts) ([]stalenessRow, error) {
	rows := make([]stalenessRow, 0, 1_440)
	for _, sigma := range noiseLevels {
		for _, maxAge := range measuredMaxAgeLevels {
			for _, ageCase := range measuredAgeCases {
				for _, gapPercent := range gapPercentLevels {
					for _, margin := range marginLevels {
						key := stalenessKey{
							checkMode:     checkModeMeasured,
							noiseSigmaMiB: sigma,
							maxAgeMillis:  maxAge,
							ageCase:       ageCase,
							gapPercent:    gapPercent,
							marginMiB:     margin,
						}
						counts := countsByKey[key]
						if counts == nil {
							return nil, fmt.Errorf("gate-sensitivity: missing measured cell %+v", key)
						}
						rows = append(rows, newStalenessRow(key, counts))
					}
				}
			}
		}
		for _, declaredMaxAge := range declaredMaxAgeLevels {
			for _, ageCase := range declaredAgeCases {
				for _, gapPercent := range gapPercentLevels {
					for _, margin := range marginLevels {
						key := stalenessKey{
							checkMode:            checkModeDeclaredOptIn,
							noiseSigmaMiB:        sigma,
							maxAgeMillis:         declaredMeasuredMaxAgeMillis,
							declaredMaxAgeMillis: declaredMaxAge,
							ageCase:              ageCase,
							gapPercent:           gapPercent,
							marginMiB:            margin,
						}
						counts := countsByKey[key]
						if counts == nil {
							return nil, fmt.Errorf("gate-sensitivity: missing declared cell %+v", key)
						}
						rows = append(rows, newStalenessRow(key, counts))
					}
				}
			}
		}
	}
	return rows, nil
}

func newStalenessRow(key stalenessKey, counts *stalenessCounts) stalenessRow {
	return stalenessRow{
		checkMode:                key.checkMode,
		noiseSigmaMiB:            key.noiseSigmaMiB,
		maxAgeMillis:             key.maxAgeMillis,
		declaredMaxAgeMillis:     key.declaredMaxAgeMillis,
		ageCase:                  key.ageCase,
		gapPercent:               key.gapPercent,
		gapMiB:                   int64(key.gapPercent) * cardMemoryMiB / 100,
		marginMiB:                key.marginMiB,
		seeds:                    len(seeds),
		trials:                   counts.trials,
		unsafe:                   counts.unsafe,
		marginBand:               counts.marginBand,
		safe:                     counts.safe,
		falseAdmit:               counts.falseAdmit,
		marginBandReject:         counts.marginBandReject,
		marginBandAccept:         counts.marginBandAccept,
		trueShortfallReject:      counts.trueShortfallReject,
		falseReject:              counts.falseReject,
		staleTrials:              counts.staleTrials,
		staleAccept:              counts.staleAccept,
		oldSampleAccept:          counts.oldSampleAccept,
		staleTelemetryRejects:    counts.staleTelemetryRejects,
		declaredStaleRejects:     counts.declaredStaleRejects,
		measuredShortfallRejects: counts.measuredShortfallRejects,
		accepted:                 counts.accepted,
	}
}

func writeStalenessCSV(path string, rows []stalenessRow) error {
	file, err := createCSV(path)
	if err != nil {
		return err
	}
	writer := csv.NewWriter(file)
	if err := writer.Write(stalenessHeader); err != nil {
		return err
	}
	for _, row := range rows {
		record := []string{
			row.checkMode,
			strconv.Itoa(row.noiseSigmaMiB),
			strconv.FormatInt(row.maxAgeMillis, 10),
			strconv.FormatInt(row.declaredMaxAgeMillis, 10),
			row.ageCase,
			strconv.Itoa(row.gapPercent),
			strconv.FormatInt(row.gapMiB, 10),
			strconv.FormatInt(row.marginMiB, 10),
			strconv.Itoa(row.seeds),
			strconv.Itoa(row.trials),
			strconv.Itoa(row.unsafe),
			strconv.Itoa(row.marginBand),
			strconv.Itoa(row.safe),
			strconv.Itoa(row.falseAdmit),
			strconv.Itoa(row.marginBandReject),
			strconv.Itoa(row.marginBandAccept),
			strconv.Itoa(row.trueShortfallReject),
			strconv.Itoa(row.falseReject),
			strconv.Itoa(row.staleTrials),
			strconv.Itoa(row.staleAccept),
			strconv.Itoa(row.oldSampleAccept),
			strconv.Itoa(row.staleTelemetryRejects),
			strconv.Itoa(row.declaredStaleRejects),
			strconv.Itoa(row.measuredShortfallRejects),
			strconv.Itoa(row.accepted),
			formatRate(row.falseAdmit, row.unsafe),
			formatRate(row.marginBandReject, row.marginBand),
			formatRate(row.marginBandAccept, row.marginBand),
			formatRate(row.trueShortfallReject, row.unsafe),
			formatRate(row.falseReject, row.safe),
			formatRate(row.staleAccept, row.staleTrials),
			formatRate(row.accepted, row.trials),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	return file.Close()
}

func runWeightExperiment() ([]weightRow, error) {
	rows := make([]weightRow, 0, len(weightLoads)*len(seeds)*len(weightDefinitions))
	for _, load := range weightLoads {
		for _, seed := range seeds {
			for _, definition := range weightDefinitions {
				config := weightTraceConfig(load, seed, definition.weights)
				if err := config.Validate(); err != nil {
					return nil, fmt.Errorf("gate-sensitivity: %s seed %d %s: %w", load.name, seed, definition.name, err)
				}
				result, _ := replay.RunPath("scored", config, definition.weights)
				rows = append(rows, weightRow{
					load:               load.name,
					seed:               seed,
					weightSet:          definition.name,
					interferenceWeight: definition.weights.Interference,
					gapWeight:          definition.weights.Gap,
					packingWeight:      definition.weights.Packing,
					started:            result.Started,
					startupFailures:    result.StartupFailures,
					completed:          result.Completed,
					deadlineMisses:     result.DeadlineMisses,
					jctP50Ticks:        result.JCTMedianTicks,
					jctP95Ticks:        result.JCTP95Ticks,
					sliceFillPeakPct:   result.SliceFillPeakPct,
					memoryFillPeakPct:  result.MemFillPeakPct,
					cardsUsedPeak:      result.CardsUsedPeak,
					podsPerCardPeak:    result.PodsPerCardPeak,
				})
			}
		}
	}
	return rows, nil
}

func weightTraceConfig(load loadDefinition, seed int64, weights scoring.Weights) replay.Config {
	return replay.Config{
		Pods:             load.pods,
		Cards:            load.cards,
		CardsPerNode:     8,
		Ticks:            60,
		ArrivalTicks:     20,
		HiddenHoldMiB:    load.hiddenHoldMiB,
		HiddenTicks:      10,
		StaleWindowTicks: 20,
		CardMemoryMiB:    4096,
		CardSliceCount:   8,
		PodSizesMiB:      []int64{256, 512, 1024},
		TenantPlan:       []string{"a", "a", "a", "a", "a", "b", "b", "b", "c", "c"},
		SensitiveEvery:   10,
		GateMarginMiB:    128,
		Weights:          weights,
		Seed:             seed,
		DeadlineTicks:    30,
	}
}

func writeWeightCSV(path string, rows []weightRow) error {
	file, err := createCSV(path)
	if err != nil {
		return err
	}
	writer := csv.NewWriter(file)
	if err := writer.Write(weightHeader); err != nil {
		return err
	}
	for _, row := range rows {
		record := []string{
			row.load,
			strconv.FormatInt(row.seed, 10),
			row.weightSet,
			formatWeight(row.interferenceWeight),
			formatWeight(row.gapWeight),
			formatWeight(row.packingWeight),
			strconv.Itoa(row.started),
			strconv.Itoa(row.startupFailures),
			strconv.Itoa(row.completed),
			strconv.Itoa(row.deadlineMisses),
			formatMetric(row.jctP50Ticks),
			formatMetric(row.jctP95Ticks),
			formatMetric(row.sliceFillPeakPct),
			formatMetric(row.memoryFillPeakPct),
			strconv.Itoa(row.cardsUsedPeak),
			formatMetric(row.podsPerCardPeak),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	return file.Close()
}

func createCSV(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return file, nil
}

func seedFor(sigma int, seed int64) int64 {
	hasher := fnv.New64a()
	fmt.Fprintf(hasher, "%d/%d", sigma, seed)
	return int64(hasher.Sum64())
}

func formatRate(numerator, denominator int) string {
	if denominator == 0 {
		return ""
	}
	return strconv.FormatFloat(float64(numerator)/float64(denominator), 'f', 6, 64)
}

func formatWeight(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func formatMetric(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 6, 64)
}
