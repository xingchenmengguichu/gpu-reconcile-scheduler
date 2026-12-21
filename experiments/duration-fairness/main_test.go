package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
)

const (
	frozenRawSHA256     = "3bbbc46b08aed4f2c53002b9315b5a812e26708c1cc58c9040b898fc5f3f061d"
	frozenSummarySHA256 = "6350f52166140f0cbb3dee61e503a497ff7437f10331bd573c958387e5019cc1"
	recomputeTolerance  = 0.002
)

func TestFrozenCriteria(t *testing.T) {
	rawPath := filepath.Join("data", "duration-fairness.csv")
	summaryPath := filepath.Join("data", "duration-fairness-summary.csv")
	rawData, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	rawSum := sha256.Sum256(rawData)
	if got := hex.EncodeToString(rawSum[:]); got != frozenRawSHA256 {
		t.Fatalf("raw CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	summaryData, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatal(err)
	}
	summarySum := sha256.Sum256(summaryData)
	if got := hex.EncodeToString(summarySum[:]); got != frozenSummarySHA256 {
		t.Fatalf("summary CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}

	rawRecords := readCSV(t, rawPath)
	if len(rawRecords) != 481 {
		t.Fatalf("raw rows = %d, want 481 including header (480 cells)", len(rawRecords))
	}
	checkHeader(t, rawRecords[0], rawHeader)
	rows := parseRawRows(t, rawRecords[1:])
	if len(rows) != 480 {
		t.Fatalf("raw data rows = %d, want 480", len(rows))
	}
	summaryRecords := readCSV(t, summaryPath)
	if len(summaryRecords) != 313 {
		t.Fatalf("summary rows = %d, want 313 including header (312 cells)", len(summaryRecords))
	}
	checkHeader(t, summaryRecords[0], []string{
		"load", "duration_profile", "arm", "metric", "mean", "ci_low", "ci_high",
		"direction", "paired_vs_fifo", "paired_vs_memory",
	})

	loads := map[string]int{"light": 500, "medium": 1_000, "tight": 1_000}
	durationNames := map[string]bool{durationShortUniform: true, durationLongHeterogeneous: true}
	knownArms := map[string]bool{
		armArrivalOrder: true, armServiceLedgerMemory: true,
		armServiceLedgerEstimate: true, armServiceLedgerAccrual: true,
	}
	seen := make(map[string]bool, 480)
	cellCounts := make(map[string]int)
	for _, row := range rows {
		offeredPods, knownLoad := loads[row.load]
		if !knownLoad || !durationNames[row.durationProfile] || !knownArms[row.arm] {
			t.Fatalf("unknown cell %s/%s/%s", row.load, row.durationProfile, row.arm)
		}
		if row.seed < 1 || row.seed > 20 {
			t.Fatalf("bad seed %d", row.seed)
		}
		key := fmt.Sprintf("%s/%s/%d/%s", row.load, row.durationProfile, row.seed, row.arm)
		if seen[key] {
			t.Fatalf("duplicate cell %s", key)
		}
		seen[key] = true
		cellCounts[row.load+"/"+row.durationProfile+"/"+row.arm]++
		if row.started < 0 || row.started > offeredPods {
			t.Fatalf("%s started = %d, want 0..%d", key, row.started, offeredPods)
		}
		if row.completed < 0 || row.completed > row.started {
			t.Fatalf("%s completed = %d, started = %d", key, row.completed, row.started)
		}
		if row.deadlineMisses < 0 || row.deadlineMisses > offeredPods {
			t.Fatalf("%s deadline_misses = %d, want 0..%d", key, row.deadlineMisses, offeredPods)
		}
		if row.deadlineMisses < offeredPods-row.completed {
			t.Fatalf("%s deadline_misses = %d below offered-completed = %d", key, row.deadlineMisses, offeredPods-row.completed)
		}
		checkClose(t, key+" throughput", row.throughput, float64(row.completed)/float64(ticks), recomputeTolerance)
		if row.averageActivePods < 0 || row.averageActivePods > float64(row.maximumActivePods)+0.001 {
			t.Fatalf("%s avg active %f exceeds max %d", key, row.averageActivePods, row.maximumActivePods)
		}
		if row.maximumActivePods < 0 || row.maximumActivePods > row.started {
			t.Fatalf("%s max active %d exceeds started %d", key, row.maximumActivePods, row.started)
		}
		if row.waitingPodTicks < 0 || row.worstTenantWaitTicks < 0 || row.worstTenantStarvation < 0 {
			t.Fatalf("%s negative waiting or starvation count", key)
		}
		if row.worstTenantStarvation > row.worstTenantWaitTicks {
			t.Fatalf("%s starvation %d exceeds wait %d", key, row.worstTenantStarvation, row.worstTenantWaitTicks)
		}
		if row.activeTicks < 0 || row.activeTicks > ticks {
			t.Fatalf("%s active_ticks = %d, want 0..%d", key, row.activeTicks, ticks)
		}
		wantActive := 0.0
		if row.activeTicks > 0 {
			wantActive = row.activeDeviationSum / float64(row.activeTicks)
		}
		checkClose(t, key+" active deviation", row.activeGPUDeviation, wantActive, recomputeTolerance)
		wantCompletion := maximumShareDeviation(map[string]int64{
			"a": row.completedGPUTimeA, "b": row.completedGPUTimeB, "c": row.completedGPUTimeC,
		}, tenantTargets)
		checkClose(t, key+" completion deviation", row.completionGPUDeviation, wantCompletion, recomputeTolerance)
	}
	if len(seen) != 480 {
		t.Fatalf("unique cells = %d, want 480", len(seen))
	}
	for _, load := range loadProfiles {
		for _, profile := range durationProfiles {
			for _, arm := range armNames {
				key := load.name + "/" + profile.name + "/" + arm
				if cellCounts[key] != len(seeds) {
					t.Fatalf("%s rows = %d, want %d", key, cellCounts[key], len(seeds))
				}
			}
		}
	}

	rawByKey := make(map[string]rawRow, len(rows))
	for _, row := range rows {
		rawByKey[fmt.Sprintf("%s/%s/%d/%s", row.load, row.durationProfile, row.seed, row.arm)] = row
	}
	pinnedCells := map[string]rawRow{
		"light/short-uniform/1/fifo": {
			load: "light", durationProfile: "short-uniform", seed: 1, arm: "fifo",
			started: 500, completed: 500, deadlineMisses: 0, throughput: 8.333,
			jobCompletionTimeP50: 6.000, jobCompletionTimeP95: 10.000,
			averageActivePods: 50.033, maximumActivePods: 158,
			worstTenantWaitTicks: 0, worstTenantStarvation: 0, waitingPodTicks: 0,
			activeGPUDeviation: 6.926, completionGPUDeviation: 2.373,
			activeDeviationSum: 200.860, activeTicks: 29,
			activeGPUTimeA: 871680, activeGPUTimeB: 569344, activeGPUTimeC: 317696,
			completedGPUTimeA: 871680, completedGPUTimeB: 569344, completedGPUTimeC: 317696,
		},
		"medium/short-uniform/1/fifo": {
			load: "medium", durationProfile: "short-uniform", seed: 1, arm: "fifo",
			started: 1000, completed: 1000, deadlineMisses: 0, throughput: 16.667,
			jobCompletionTimeP50: 7.000, jobCompletionTimeP95: 12.000,
			averageActivePods: 100.033, maximumActivePods: 268,
			worstTenantWaitTicks: 4, worstTenantStarvation: 3, waitingPodTicks: 1308,
			activeGPUDeviation: 3.583, completionGPUDeviation: 1.404,
			activeDeviationSum: 114.651, activeTicks: 32,
			activeGPUTimeA: 1796608, activeGPUTimeB: 1103616, activeGPUTimeC: 662528,
			completedGPUTimeA: 1796608, completedGPUTimeB: 1103616, completedGPUTimeC: 662528,
		},
		"medium/long-hetero/1/fifo": {
			load: "medium", durationProfile: "long-hetero", seed: 1, arm: "fifo",
			started: 1000, completed: 975, deadlineMisses: 161, throughput: 16.250,
			jobCompletionTimeP50: 19.000, jobCompletionTimeP95: 36.000,
			averageActivePods: 195.483, maximumActivePods: 264,
			worstTenantWaitTicks: 21, worstTenantStarvation: 20, waitingPodTicks: 8047,
			activeGPUDeviation: 3.408, completionGPUDeviation: 0.394,
			activeDeviationSum: 204.482, activeTicks: 60,
			activeGPUTimeA: 3517184, activeGPUTimeB: 2039808, activeGPUTimeC: 1387520,
			completedGPUTimeA: 3295232, completedGPUTimeB: 1949184, completedGPUTimeC: 1339392,
		},
		"tight/short-uniform/1/fifo": {
			load: "tight", durationProfile: "short-uniform", seed: 1, arm: "fifo",
			started: 1000, completed: 1000, deadlineMisses: 54, throughput: 16.667,
			jobCompletionTimeP50: 17.000, jobCompletionTimeP95: 31.000,
			averageActivePods: 100.033, maximumActivePods: 139,
			worstTenantWaitTicks: 26, worstTenantStarvation: 25, waitingPodTicks: 11610,
			activeGPUDeviation: 4.205, completionGPUDeviation: 1.404,
			activeDeviationSum: 227.080, activeTicks: 54,
			activeGPUTimeA: 1796608, activeGPUTimeB: 1103616, activeGPUTimeC: 662528,
			completedGPUTimeA: 1796608, completedGPUTimeB: 1103616, completedGPUTimeC: 662528,
		},
		"tight/long-hetero/1/fifo": {
			load: "tight", durationProfile: "long-hetero", seed: 1, arm: "fifo",
			started: 725, completed: 599, deadlineMisses: 650, throughput: 9.983,
			jobCompletionTimeP50: 27.000, jobCompletionTimeP95: 46.000,
			averageActivePods: 126.433, maximumActivePods: 137,
			worstTenantWaitTicks: 46, worstTenantStarvation: 45, waitingPodTicks: 26221,
			activeGPUDeviation: 5.066, completionGPUDeviation: 1.474,
			activeDeviationSum: 303.933, activeTicks: 60,
			activeGPUTimeA: 2224896, activeGPUTimeB: 1272320, activeGPUTimeC: 954880,
			completedGPUTimeA: 1887744, completedGPUTimeB: 1085440, completedGPUTimeC: 813056,
		},
		"tight/long-hetero/1/service_ledger_memory": {
			load: "tight", durationProfile: "long-hetero", seed: 1, arm: "service_ledger_memory",
			started: 746, completed: 614, deadlineMisses: 641, throughput: 10.233,
			jobCompletionTimeP50: 27.000, jobCompletionTimeP95: 46.000,
			averageActivePods: 128.567, maximumActivePods: 139,
			worstTenantWaitTicks: 47, worstTenantStarvation: 46, waitingPodTicks: 25911,
			activeGPUDeviation: 6.571, completionGPUDeviation: 2.668,
			activeDeviationSum: 394.287, activeTicks: 60,
			activeGPUTimeA: 2093824, activeGPUTimeB: 1323264, activeGPUTimeC: 1017344,
			completedGPUTimeA: 1798656, completedGPUTimeB: 1149696, completedGPUTimeC: 851712,
		},
		"tight/long-hetero/1/service_ledger_estimate": {
			load: "tight", durationProfile: "long-hetero", seed: 1, arm: "service_ledger_estimate",
			started: 756, completed: 625, deadlineMisses: 618, throughput: 10.417,
			jobCompletionTimeP50: 26.000, jobCompletionTimeP95: 46.000,
			averageActivePods: 131.300, maximumActivePods: 143,
			worstTenantWaitTicks: 48, worstTenantStarvation: 47, waitingPodTicks: 25267,
			activeGPUDeviation: 5.447, completionGPUDeviation: 1.965,
			activeDeviationSum: 326.790, activeTicks: 60,
			activeGPUTimeA: 2111488, activeGPUTimeB: 1354496, activeGPUTimeC: 974080,
			completedGPUTimeA: 1805568, completedGPUTimeB: 1135872, completedGPUTimeC: 817408,
		},
		"tight/long-hetero/1/service_ledger_accrual": {
			load: "tight", durationProfile: "long-hetero", seed: 1, arm: "service_ledger_accrual",
			started: 742, completed: 616, deadlineMisses: 640, throughput: 10.267,
			jobCompletionTimeP50: 27.000, jobCompletionTimeP95: 46.000,
			averageActivePods: 128.700, maximumActivePods: 142,
			worstTenantWaitTicks: 47, worstTenantStarvation: 46, waitingPodTicks: 25809,
			activeGPUDeviation: 6.857, completionGPUDeviation: 0.566,
			activeDeviationSum: 411.427, activeTicks: 60,
			activeGPUTimeA: 2199296, activeGPUTimeB: 1331968, activeGPUTimeC: 903424,
			completedGPUTimeA: 1892096, completedGPUTimeB: 1108480, completedGPUTimeC: 765440,
		},
		"tight/long-hetero/20/service_ledger_accrual": {
			load: "tight", durationProfile: "long-hetero", seed: 20, arm: "service_ledger_accrual",
			started: 684, completed: 557, deadlineMisses: 665, throughput: 9.283,
			jobCompletionTimeP50: 26.000, jobCompletionTimeP95: 47.000,
			averageActivePods: 120.550, maximumActivePods: 130,
			worstTenantWaitTicks: 48, worstTenantStarvation: 47, waitingPodTicks: 27328,
			activeGPUDeviation: 7.596, completionGPUDeviation: 0.657,
			activeDeviationSum: 455.730, activeTicks: 60,
			activeGPUTimeA: 2185472, activeGPUTimeB: 1348608, activeGPUTimeC: 928768,
			completedGPUTimeA: 1808384, completedGPUTimeB: 1105152, completedGPUTimeC: 751360,
		},
	}
	for key, want := range pinnedCells {
		got, found := rawByKey[key]
		if !found {
			t.Fatalf("missing pinned cell %s", key)
		}
		if got != want {
			t.Fatalf("cell %s = %+v, want %+v", key, got, want)
		}
	}

	repeatRaw, err := os.ReadFile(filepath.Join("data", "duration-fairness-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	repeatSummary, err := os.ReadFile(filepath.Join("data", "duration-fairness-summary-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	deterministic := bytes.Equal(rawData, repeatRaw) && bytes.Equal(summaryData, repeatSummary)
	wantVerdicts := []hypothesisVerdict{
		{name: "H1", supported: false},
		{name: "H2", supported: true},
		{name: "H3", supported: true},
		{name: "H4", supported: true},
		{name: "H5", supported: true},
	}
	if got := evaluateHypotheses(rows, deterministic); !reflect.DeepEqual(got, wantVerdicts) {
		t.Fatalf("verdicts = %+v, want %+v", got, wantVerdicts)
	}
}

func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	rawData, err := os.ReadFile(filepath.Join("data", "duration-fairness.csv"))
	if err != nil {
		t.Fatal(err)
	}
	rawRepeat, err := os.ReadFile(filepath.Join("data", "duration-fairness-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	summaryData, err := os.ReadFile(filepath.Join("data", "duration-fairness-summary.csv"))
	if err != nil {
		t.Fatal(err)
	}
	summaryRepeat, err := os.ReadFile(filepath.Join("data", "duration-fairness-summary-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		name string
		data []byte
		want string
	}{
		{"data/duration-fairness.csv", rawData, frozenRawSHA256},
		{"data/duration-fairness-repeat.csv", rawRepeat, frozenRawSHA256},
		{"data/duration-fairness-summary.csv", summaryData, frozenSummarySHA256},
		{"data/duration-fairness-summary-repeat.csv", summaryRepeat, frozenSummarySHA256},
	} {
		sum := sha256.Sum256(file.data)
		if got := hex.EncodeToString(sum[:]); got != file.want {
			t.Fatalf("%s SHA-256 = %s, want %s", file.name, got, file.want)
		}
	}
	if !bytes.Equal(rawData, rawRepeat) {
		t.Fatal("raw CSV and repeat CSV differ")
	}
	if !bytes.Equal(summaryData, summaryRepeat) {
		t.Fatal("summary CSV and summary repeat CSV differ")
	}
}

func TestReproducesLedgerWiringMemoryBaseline(t *testing.T) {
	ourRows := readCSVMap(t, filepath.Join("data", "duration-fairness.csv"))
	ledgerRows := readCSVMap(t, filepath.Join("..", "ledger-wiring", "data", "ledger-wiring.csv"))
	ledgerByKey := make(map[string]map[string]string, len(ledgerRows))
	for _, row := range ledgerRows {
		ledgerByKey[row["load"]+"/"+row["seed"]+"/"+row["arm"]] = row
	}
	sharedColumns := [][2]string{
		{"started", "started"},
		{"completed", "completed"},
		{"deadline_misses", "deadline_misses"},
		{"jct_p50_ticks", "jct_p50_ticks"},
		{"jct_p95_ticks", "jct_p95_ticks"},
		{"active_gpu_time_share_dev_pp", "active_share_dev_pp"},
	}
	matched := 0
	for _, row := range ourRows {
		if row["duration_profile"] != durationShortUniform {
			continue
		}
		ledgerArm := ""
		switch row["arm"] {
		case armArrivalOrder:
			ledgerArm = "fifo"
		case armServiceLedgerMemory:
			ledgerArm = "service_ledger"
		default:
			continue
		}
		ledger, found := ledgerByKey[row["load"]+"/"+row["seed"]+"/"+ledgerArm]
		if !found {
			t.Fatalf("missing ledger-wiring cell for %s/%s/%s", row["load"], row["seed"], ledgerArm)
		}
		for _, pair := range sharedColumns {
			if row[pair[0]] != ledger[pair[1]] {
				t.Fatalf("%s/%s/%s %s = %q, ledger-wiring %s = %q",
					row["load"], row["seed"], row["arm"], pair[0], row[pair[0]], pair[1], ledger[pair[1]])
			}
		}
		matched++
	}
	if matched != 120 {
		t.Fatalf("matched baseline rows = %d, want 120", matched)
	}
}

func TestSummaryRecomputedFromRaw(t *testing.T) {
	rawRecords := readCSV(t, filepath.Join("data", "duration-fairness.csv"))
	rows := parseRawRows(t, rawRecords[1:])
	metricByName := make(map[string]metric, len(summaryMetrics))
	for _, summaryMetric := range summaryMetrics {
		metricByName[summaryMetric.name] = summaryMetric
	}
	byCellArm := make(map[string][]rawRow)
	for _, row := range rows {
		key := row.load + "/" + row.durationProfile + "/" + row.arm
		byCellArm[key] = append(byCellArm[key], row)
	}
	records := readCSV(t, filepath.Join("data", "duration-fairness-summary.csv"))
	if len(records) != 313 {
		t.Fatalf("summary rows = %d, want 313 including header", len(records))
	}
	seen := make(map[string]bool, 312)
	for _, record := range records[1:] {
		if len(record) != 10 {
			t.Fatalf("summary row %v has %d columns, want 10", record, len(record))
		}
		load, profile, arm, metricName := record[0], record[1], record[2], record[3]
		key := load + "/" + profile + "/" + arm + "/" + metricName
		if seen[key] {
			t.Fatalf("duplicate summary cell %s", key)
		}
		seen[key] = true
		summaryMetric, found := metricByName[metricName]
		if !found {
			t.Fatalf("unknown summary metric %q", metricName)
		}
		armRows := byCellArm[load+"/"+profile+"/"+arm]
		values := make([]float64, 0, len(armRows))
		for _, row := range armRows {
			values = append(values, summaryMetric.value(row))
		}
		cellKey := load + "/" + profile + "/" + arm + "/" + metricName
		mean, low, high := summarize(values, cellKey)
		againMean, againLow, againHigh := summarize(values, cellKey)
		if mean != againMean || low != againLow || high != againHigh {
			t.Fatalf("bootstrap is not deterministic for %s", key)
		}
		checkClose(t, key+" mean", parseFloat(t, record[4]), mean, recomputeTolerance)
		checkClose(t, key+" ci_low", parseFloat(t, record[5]), low, recomputeTolerance)
		checkClose(t, key+" ci_high", parseFloat(t, record[6]), high, recomputeTolerance)
		if low > mean || mean > high {
			t.Fatalf("summary %s CI does not contain mean: %f/%f/%f", key, low, mean, high)
		}
		wantDirection := "-"
		switch summaryMetric.better {
		case "higher":
			wantDirection = "higher_is_better"
		case "lower":
			wantDirection = "lower_is_better"
		}
		if record[7] != wantDirection {
			t.Fatalf("summary %s direction = %q, want %q", key, record[7], wantDirection)
		}
		wantFIFO := "-"
		if arm != armArrivalOrder && summaryMetric.better != "" {
			wantFIFO = pairedCounts(armRows, bySeed(byCellArm[load+"/"+profile+"/"+armArrivalOrder]), summaryMetric)
		}
		if record[8] != wantFIFO {
			t.Fatalf("summary %s paired_vs_fifo = %q, recomputed %q", key, record[8], wantFIFO)
		}
		wantMemory := "-"
		if arm != armServiceLedgerMemory && summaryMetric.better != "" {
			wantMemory = pairedCounts(armRows, bySeed(byCellArm[load+"/"+profile+"/"+armServiceLedgerMemory]), summaryMetric)
		}
		if record[9] != wantMemory {
			t.Fatalf("summary %s paired_vs_memory = %q, recomputed %q", key, record[9], wantMemory)
		}
	}
	if len(seen) != 312 {
		t.Fatalf("unique summary cells = %d, want 312", len(seen))
	}
}

func bySeed(rows []rawRow) map[int64]rawRow {
	bySeed := make(map[int64]rawRow, len(rows))
	for _, row := range rows {
		bySeed[row.seed] = row
	}
	return bySeed
}

func TestPercentilesUseRoundedIndex(t *testing.T) {
	p50, p95 := percentiles([]float64{10, 20, 30, 40, 50})
	if p50 != 30 || p95 != 50 {
		t.Fatalf("rounded-index percentiles = %v/%v, want 30/50", p50, p95)
	}
	if p50, p95 := percentiles(nil); p50 != 0 || p95 != 0 {
		t.Fatalf("empty percentiles = %v/%v, want 0", p50, p95)
	}
}

func TestLongHeterogeneousDurationBuckets(t *testing.T) {
	want := []struct {
		bucket   int
		duration int
	}{
		{0, 2}, {3, 5}, {24, 2}, {25, 6}, {29, 10}, {54, 10}, {55, 11},
		{64, 20}, {79, 15}, {80, 21}, {99, 30},
	}
	for _, item := range want {
		if got := longHeterogeneousDurationForBucket(item.bucket); got != item.duration {
			t.Fatalf("bucket %d duration = %d, want %d", item.bucket, got, item.duration)
		}
	}
	minimum, maximum, total := 100, 0, 0
	for bucket := 0; bucket < 100; bucket++ {
		duration := longHeterogeneousDurationForBucket(bucket)
		if duration < minimum {
			minimum = duration
		}
		if duration > maximum {
			maximum = duration
		}
		total += duration
	}
	if minimum != 2 || maximum != 30 || total != 1211 {
		t.Fatalf("long-hetero bucket mapping = min %d max %d sum %d, want 2/30/1211", minimum, maximum, total)
	}
	shortPods := makePods(loadProfiles[0], durationProfiles[0], 1)
	longPods := makePods(loadProfiles[0], durationProfiles[1], 1)
	sawLong := false
	for index := range shortPods {
		if shortPods[index].duration < 2 || shortPods[index].duration > 10 {
			t.Fatalf("short duration %d out of 2..10", shortPods[index].duration)
		}
		if longPods[index].duration < 2 || longPods[index].duration > 30 {
			t.Fatalf("long duration %d out of 2..30", longPods[index].duration)
		}
		if longPods[index].duration > 10 {
			sawLong = true
		}
	}
	if !sawLong {
		t.Fatal("long-hetero profile produced no duration above 10 ticks")
	}
}

func TestTenantTargetsAreArrivalCountShares(t *testing.T) {
	counts := make(map[string]int)
	for _, tenant := range tenantPlan {
		counts[tenant]++
	}
	total := len(tenantPlan)
	for _, tenant := range tenantNames {
		want := float64(counts[tenant]) * 100 / float64(total)
		if tenantTargets[tenant] != want {
			t.Fatalf("target for %s = %v, want %v", tenant, tenantTargets[tenant], want)
		}
	}
	if tenantTargets["a"] != 50 || tenantTargets["b"] != 30 || tenantTargets["c"] != 20 {
		t.Fatalf("targets = %v, want 50/30/20", tenantTargets)
	}
}

func TestArtifactSidecarMatchesArtifact(t *testing.T) {
	sidecarPath := filepath.Join("data", "duration-fairness.csv.meta.json")
	root := filepath.Join("..", "..")
	if err := artifactmeta.Verify(sidecarPath, root); err != nil {
		t.Fatal(err)
	}
}

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func readCSVMap(t *testing.T, path string) []map[string]string {
	t.Helper()
	records := readCSV(t, path)
	if len(records) < 2 {
		t.Fatalf("%s has no data rows", path)
	}
	header := records[0]
	rows := make([]map[string]string, 0, len(records)-1)
	for _, record := range records[1:] {
		if len(record) != len(header) {
			t.Fatalf("%s row %v has %d columns, want %d", path, record, len(record), len(header))
		}
		row := make(map[string]string, len(header))
		for index, name := range header {
			row[name] = record[index]
		}
		rows = append(rows, row)
	}
	return rows
}

func parseRawRows(t *testing.T, records [][]string) []rawRow {
	t.Helper()
	rows := make([]rawRow, 0, len(records))
	for _, record := range records {
		if len(record) != len(rawHeader) {
			t.Fatalf("raw row %v has %d columns, want %d", record, len(record), len(rawHeader))
		}
		rows = append(rows, rawRow{
			load:                   record[0],
			durationProfile:        record[1],
			seed:                   parseInt64(t, record[2]),
			arm:                    record[3],
			started:                atoi(t, record[4]),
			completed:              atoi(t, record[5]),
			deadlineMisses:         atoi(t, record[6]),
			throughput:             parseFloat(t, record[7]),
			jobCompletionTimeP50:   parseFloat(t, record[8]),
			jobCompletionTimeP95:   parseFloat(t, record[9]),
			averageActivePods:      parseFloat(t, record[10]),
			maximumActivePods:      atoi(t, record[11]),
			worstTenantWaitTicks:   atoi(t, record[12]),
			worstTenantStarvation:  atoi(t, record[13]),
			waitingPodTicks:        parseInt64(t, record[14]),
			activeGPUDeviation:     parseFloat(t, record[15]),
			completionGPUDeviation: parseFloat(t, record[16]),
			activeDeviationSum:     parseFloat(t, record[17]),
			activeTicks:            atoi(t, record[18]),
			activeGPUTimeA:         parseInt64(t, record[19]),
			activeGPUTimeB:         parseInt64(t, record[20]),
			activeGPUTimeC:         parseInt64(t, record[21]),
			completedGPUTimeA:      parseInt64(t, record[22]),
			completedGPUTimeB:      parseInt64(t, record[23]),
			completedGPUTimeC:      parseInt64(t, record[24]),
		})
	}
	return rows
}

func checkHeader(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("header = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("header[%d] = %q, want %q", index, got[index], want[index])
		}
	}
}

func checkClose(t *testing.T, label string, got, want, tolerance float64) {
	t.Helper()
	if math.IsNaN(got) || math.IsNaN(want) || math.Abs(got-want) > tolerance {
		t.Fatalf("%s = %f, want %f (tolerance %g)", label, got, want, tolerance)
	}
}

func atoi(t *testing.T, raw string) int {
	t.Helper()
	value, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("integer %q: %v", raw, err)
	}
	return value
}

func parseInt64(t *testing.T, raw string) int64 {
	t.Helper()
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		t.Fatalf("integer %q: %v", raw, err)
	}
	return value
}

func parseFloat(t *testing.T, raw string) float64 {
	t.Helper()
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("float %q: %v", raw, err)
	}
	return value
}
