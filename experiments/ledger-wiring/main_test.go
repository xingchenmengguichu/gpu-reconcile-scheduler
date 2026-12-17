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
	rawPath := "data/ledger-wiring.csv"
	summaryPath := "data/ledger-wiring-summary.csv"
	rawData, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawData)
	if got := hex.EncodeToString(sum[:]); got != "98a9245aa1ae44d71688dc6ee168fb921bd917a4c23c2f3ac1f29a7b4ca548cb" {
		t.Fatalf("raw CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	summaryData, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatal(err)
	}
	sum = sha256.Sum256(summaryData)
	if got := hex.EncodeToString(sum[:]); got != "d385dfc76ab9ced7656b281a57b93717d49db9d48ad13c5d5b4f49dfcb028d64" {
		t.Fatalf("summary CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	for _, pair := range [][2]string{
		{rawPath, "data/ledger-wiring-repeat.csv"},
		{summaryPath, "data/ledger-wiring-summary-repeat.csv"},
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

	raw := readCSV(t, rawPath)
	if len(raw) != 121 {
		t.Fatalf("raw rows = %d, want 121 including header", len(raw))
	}
	wantRawHeader := []string{
		"load", "seed", "arm", "started", "completed", "deadline_misses",
		"jct_p50_ticks", "jct_p95_ticks", "active_share_dev_pp",
	}
	checkHeader(t, raw[0], wantRawHeader)
	summary := readCSV(t, summaryPath)
	if len(summary) != 37 {
		t.Fatalf("summary rows = %d, want 37 including header", len(summary))
	}
	wantSummaryHeader := []string{
		"load", "arm", "metric", "mean", "ci_low", "ci_high", "direction", "paired_vs_fifo",
	}
	checkHeader(t, summary[0], wantSummaryHeader)

	type key struct {
		load, seed, arm string
	}
	seen := make(map[key]bool, 120)
	type agg struct {
		started, completed, misses int
		activeDeviation            float64
	}
	totals := make(map[string]*agg)
	cells := map[string]bool{"light": true, "medium": true, "tight": true}
	arms := map[string]bool{"fifo": true, "service_ledger": true}
	for _, row := range raw[1:] {
		if len(row) != len(wantRawHeader) {
			t.Fatalf("raw row %v has %d columns", row, len(row))
		}
		load, seed, arm := row[0], row[1], row[2]
		if !cells[load] || !arms[arm] {
			t.Fatalf("unknown cell %s/%s/%s", load, seed, arm)
		}
		seedNum, err := strconv.Atoi(seed)
		if err != nil || seedNum < 1 || seedNum > 20 {
			t.Fatalf("bad seed %q", seed)
		}
		k := key{load: load, seed: seed, arm: arm}
		if seen[k] {
			t.Fatalf("duplicate cell %+v", k)
		}
		seen[k] = true
		started := atoi(t, row[3])
		completed := atoi(t, row[4])
		misses := atoi(t, row[5])
		deviation, err := strconv.ParseFloat(row[8], 64)
		if err != nil {
			t.Fatal(err)
		}
		keyName := load + "/" + arm
		if totals[keyName] == nil {
			totals[keyName] = &agg{}
		}
		a := totals[keyName]
		a.started += started
		a.completed += completed
		a.misses += misses
		a.activeDeviation += deviation
		wantPods := 1000
		if load == "light" {
			wantPods = 500
		}
		if started != wantPods || completed != wantPods {
			t.Fatalf("cell %+v started/completed = %d/%d, want %d", k, started, completed, wantPods)
		}
	}
	if len(seen) != 120 {
		t.Fatalf("unique cells = %d, want 120", len(seen))
	}

	// H1' (fairness replacement, 2026-12-17 addendum) is not supported: the
	// ledger arm did not beat FIFO by 0.5 pp in the tight load; it is worse.
	// Pin the negative result so the page cannot silently drop it.
	fifo := totals["tight/fifo"]
	ledger := totals["tight/service_ledger"]
	if fifo == nil || ledger == nil {
		t.Fatal("missing tight load aggregates")
	}
	if (fifo.activeDeviation-ledger.activeDeviation)/20 >= 0.5-1e-9 {
		t.Fatalf("H1' unexpectedly supported: fifo=%f ledger=%f", fifo.activeDeviation, ledger.activeDeviation)
	}
	if math.Abs(fifo.activeDeviation-113.622) > 1e-6 || math.Abs(ledger.activeDeviation-214.274) > 1e-6 {
		t.Fatalf("pinned tight active deviation sums = %f/%f, want 113.622/214.274", fifo.activeDeviation, ledger.activeDeviation)
	}
	// H2 (completion) is supported: completion equals FIFO in every load.
	for _, load := range []string{"light", "medium", "tight"} {
		if totals[load+"/fifo"].completed != totals[load+"/service_ledger"].completed {
			t.Fatalf("H2 failed for %s: %+v vs %+v", load, totals[load+"/fifo"], totals[load+"/service_ledger"])
		}
	}
	if fifo.misses != 1301 || ledger.misses != 1290 {
		t.Fatalf("tight deadline misses = %d/%d, want fifo 1301 ledger 1290", fifo.misses, ledger.misses)
	}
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
