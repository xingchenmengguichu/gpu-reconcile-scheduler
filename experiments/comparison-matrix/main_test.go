package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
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
