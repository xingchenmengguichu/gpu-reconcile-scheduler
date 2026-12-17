package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"math"
	"os"
	"strconv"
	"testing"
)

func TestFrozenCriteria(t *testing.T) {
	rawPath := "data/comparison-matrix.csv"
	summaryPath := "data/comparison-matrix-summary.csv"
	rawData, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawData)
	if got := hex.EncodeToString(sum[:]); got != "5e97115958004c2ee4436919460c7cc3df9ac37f78507df80bd984c6534ada9a" {
		t.Fatalf("raw CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	summaryData, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatal(err)
	}
	sum = sha256.Sum256(summaryData)
	if got := hex.EncodeToString(sum[:]); got != "95f2dce3b362f2a08dd2f0e8a9185984b44096245ad1752a162738ab9b32dcfa" {
		t.Fatalf("summary CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}

	raw := readCSV(t, rawPath)
	if len(raw) != 241 {
		t.Fatalf("raw rows = %d, want 241 including header", len(raw))
	}
	wantRawHeader := []string{
		"load", "seed", "arm", "started", "startup_failures", "completed", "deadline_misses",
		"jct_p50_ticks", "jct_p95_ticks", "slice_fill_peak_pct", "mem_fill_peak_pct",
		"stale_pp", "cumulative_pp",
	}
	checkHeader(t, raw[0], wantRawHeader)
	summary := readCSV(t, summaryPath)
	if len(summary) != 121 {
		t.Fatalf("summary rows = %d, want 121 including header", len(summary))
	}
	wantSummaryHeader := []string{
		"load", "arm", "metric", "mean", "ci_low", "ci_high", "direction", "paired_vs_declared",
	}
	checkHeader(t, summary[0], wantSummaryHeader)

	type cell struct {
		load, seed, arm string
	}
	seen := make(map[cell]bool, 240)
	loads := map[string]bool{"light": true, "medium": true, "tight": true}
	arms := map[string]bool{"declared": true, "gate": true, "gate_scored": true, "gate_scored_packing": true}
	var gateFailures int
	declaredFailures := map[string]int{}
	completed := map[string]int{}
	deadlineMisses := map[string]int{}
	for _, row := range raw[1:] {
		if len(row) != len(wantRawHeader) {
			t.Fatalf("raw row %v has %d columns", row, len(row))
		}
		load, seed, arm := row[0], row[1], row[2]
		if !loads[load] || !arms[arm] {
			t.Fatalf("unknown cell %s/%s/%s", load, seed, arm)
		}
		seedNum, err := strconv.Atoi(seed)
		if err != nil || seedNum < 1 || seedNum > 20 {
			t.Fatalf("bad seed %q", seed)
		}
		key := cell{load: load, seed: seed, arm: arm}
		if seen[key] {
			t.Fatalf("duplicate cell %+v", key)
		}
		seen[key] = true
		started, failures, done, misses := atoi(t, row[3]), atoi(t, row[4]), atoi(t, row[5]), atoi(t, row[6])
		completed[load+"/"+arm] += done
		deadlineMisses[load+"/"+arm] += misses
		if arm == "declared" {
			declaredFailures[load] += failures
			continue
		}
		if arm != "declared" {
			gateFailures += failures
		}
		wantPods := 500
		if load != "light" {
			wantPods = 1000
		}
		if started != wantPods || done != wantPods {
			t.Fatalf("cell %+v started/completed = %d/%d, want %d", key, started, done, wantPods)
		}
	}
	if len(seen) != 240 {
		t.Fatalf("unique cells = %d, want 240", len(seen))
	}
	if gateFailures != 0 {
		t.Fatalf("H1 failed: gate arms recorded %d startup failures", gateFailures)
	}
	if declaredFailures["light"] != 0 || declaredFailures["medium"] != 2570 || declaredFailures["tight"] != 15454 {
		t.Fatalf("declared failures = %+v, want light 0 medium 2570 tight 15454", declaredFailures)
	}
	for load, pods := range map[string]int{"light": 10000, "medium": 20000, "tight": 20000} {
		for arm := range arms {
			if got := completed[load+"/"+arm]; got != pods {
				t.Fatalf("H2 failed: %s/%s completed = %d, want %d", load, arm, got, pods)
			}
		}
	}
	if completed["light/gate"] != completed["light/declared"] ||
		completed["medium/gate"] != completed["medium/declared"] ||
		completed["tight/gate"] != completed["tight/declared"] {
		t.Fatal("H2 failed: gate completion differs from declared")
	}
	// The tight-load deadline cost is the reported negative result; pin it so a
	// silent change cannot turn the page into a positive-only claim.
	if got := deadlineMisses["tight/declared"]; got != 427 {
		t.Fatalf("tight declared deadline misses = %d, want 427", got)
	}
	for arm, want := range map[string]int{"gate": 1317, "gate_scored": 1291, "gate_scored_packing": 1301} {
		if got := deadlineMisses["tight/"+arm]; got != want {
			t.Fatalf("tight %s deadline misses = %d, want %d", arm, got, want)
		}
	}
}

func TestRepeatArtifactsMatch(t *testing.T) {
	for _, pair := range [][2]string{
		{"data/comparison-matrix.csv", "data/comparison-matrix-repeat.csv"},
		{"data/comparison-matrix-summary.csv", "data/comparison-matrix-summary-repeat.csv"},
	} {
		first, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatal(err)
		}
		repeat, err := os.ReadFile(pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if string(first) != string(repeat) {
			t.Fatalf("H3 failed: %s and %s differ", pair[0], pair[1])
		}
	}
}

func parseRawRows(t *testing.T) []rawRow {
	t.Helper()
	records := readCSV(t, "data/comparison-matrix.csv")
	if len(records) < 2 {
		t.Fatal("raw CSV has no data rows")
	}
	parseFloat := func(value string) float64 {
		if value == "" {
			return math.NaN()
		}
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil {
			t.Fatalf("float %q: %v", value, err)
		}
		return parsed
	}
	rows := make([]rawRow, 0, len(records)-1)
	for _, rec := range records[1:] {
		seed, err := strconv.ParseInt(rec[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, rawRow{
			load: rec[0], seed: seed, arm: rec[2],
			started: atoi(t, rec[3]), startupFailures: atoi(t, rec[4]),
			completed: atoi(t, rec[5]), deadlineMisses: atoi(t, rec[6]),
			jctP50: parseFloat(rec[7]), jctP95: parseFloat(rec[8]),
			sliceFill: parseFloat(rec[9]), memFill: parseFloat(rec[10]),
			stalePP: parseFloat(rec[11]), cumulativePP: parseFloat(rec[12]),
		})
	}
	return rows
}

func TestSummaryRecomputedFromRaw(t *testing.T) {
	rows := parseRawRows(t)
	metricByName := make(map[string]metric, len(metrics))
	for _, m := range metrics {
		metricByName[m.name] = m
	}
	rawByKey := make(map[string][]rawRow)
	for _, r := range rows {
		rawByKey[r.load+"/"+r.arm] = append(rawByKey[r.load+"/"+r.arm], r)
	}
	summary := readCSV(t, "data/comparison-matrix-summary.csv")
	if len(summary) != 121 {
		t.Fatalf("summary rows = %d, want 121", len(summary))
	}
	compare := func(label, committed string, recomputed float64, tolerance float64) {
		t.Helper()
		if math.IsNaN(recomputed) {
			if committed != "" {
				t.Fatalf("%s = %q, recomputed is NaN", label, committed)
			}
			return
		}
		if committed == "" {
			t.Fatalf("%s is blank, recomputed = %f", label, recomputed)
		}
		got, err := strconv.ParseFloat(committed, 64)
		if err != nil {
			t.Fatalf("%s = %q: %v", label, committed, err)
		}
		if math.Abs(got-recomputed) > tolerance {
			t.Fatalf("%s = %q, recomputed = %f (tolerance %g)", label, committed, recomputed, tolerance)
		}
	}
	// Raw CSV floats are rounded to three decimals, so summary recomputation
	// from raw can differ by at most a few last-digit units; 0.002 absorbs the
	// raw rounding while still detecting a drifted summary.
	const tolerance = 0.002
	for _, rec := range summary[1:] {
		key := rec[0] + "/" + rec[1]
		m, ok := metricByName[rec[2]]
		if !ok {
			t.Fatalf("unknown metric %q", rec[2])
		}
		armRows := rawByKey[key]
		values := make([]float64, 0, len(armRows))
		for _, r := range armRows {
			values = append(values, m.value(r))
		}
		mean, low, high := summarize(values, rec[0]+"/"+rec[1]+"/"+rec[2])
		againMean, againLow, againHigh := summarize(values, rec[0]+"/"+rec[1]+"/"+rec[2])
		same := func(a, b float64) bool { return (math.IsNaN(a) && math.IsNaN(b)) || a == b }
		if !same(mean, againMean) || !same(low, againLow) || !same(high, againHigh) {
			t.Fatalf("bootstrap is not deterministic for %s/%s", key, rec[2])
		}
		compare(key+" "+rec[2]+" mean", rec[3], mean, tolerance)
		compare(key+" "+rec[2]+" ci_low", rec[4], low, tolerance)
		compare(key+" "+rec[2]+" ci_high", rec[5], high, tolerance)
		if !math.IsNaN(low) && !math.IsNaN(high) && (low > mean || mean > high) {
			t.Fatalf("summary %s %s CI does not contain mean: %f/%f/%f", key, rec[2], low, mean, high)
		}
		wantDirection := "-"
		switch m.better {
		case "higher":
			wantDirection = "higher_is_better"
		case "lower":
			wantDirection = "lower_is_better"
		}
		if rec[6] != wantDirection {
			t.Fatalf("summary %s %s direction = %q, want %q", key, rec[2], rec[6], wantDirection)
		}
		paired := "-"
		if m.better != "" && rec[1] != "declared" {
			baseline := make(map[int64]rawRow)
			for _, r := range rawByKey[rec[0]+"/declared"] {
				baseline[r.seed] = r
			}
			better, ties, worse := 0, 0, 0
			for _, r := range armRows {
				diff := m.value(r) - m.value(baseline[r.seed])
				switch {
				case math.Abs(diff) < 1e-9:
					ties++
				case (diff > 0) == (m.better == "higher"):
					better++
				default:
					worse++
				}
			}
			paired = strconv.Itoa(better) + "/" + strconv.Itoa(ties) + "/" + strconv.Itoa(worse)
		}
		if paired != rec[7] {
			t.Fatalf("summary %s %s paired = %s, recomputed = %s", key, rec[2], rec[7], paired)
		}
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

func checkHeader(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("header = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("header[%d] = %q, want %q", i, got[i], want[i])
		}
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
