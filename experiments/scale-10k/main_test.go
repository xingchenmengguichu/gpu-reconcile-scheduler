package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPercentilesUseRoundedIndex(t *testing.T) {
	p50, p99 := percentiles([]float64{10, 20, 30, 40, 50})
	if p50 != 30 || p99 != 50 {
		t.Fatalf("rounded-index percentiles = %v/%v, want 30/50", p50, p99)
	}
	if p50, p99 := percentiles(nil); p50 != 0 || p99 != 0 {
		t.Fatalf("empty percentiles = %v/%v, want 0", p50, p99)
	}
}

func TestCellTimeoutBoundsWholeCell(t *testing.T) {
	done := make(chan struct{})
	_, err := runWithCellTimeout(1000, 10*time.Millisecond, func() traceRow {
		<-done
		return traceRow{}
	})
	close(done)
	if err == nil {
		t.Fatal("runWithCellTimeout did not time out")
	}
	if !strings.Contains(err.Error(), "cell cards=1000 exceeded") || !strings.Contains(err.Error(), "engine not viable at this size") {
		t.Fatalf("timeout error = %q", err)
	}
	row, err := runWithCellTimeout(1000, time.Second, func() traceRow { return traceRow{cards: 1000} })
	if err != nil || row.cards != 1000 {
		t.Fatalf("fast cell = %+v, err=%v", row, err)
	}
}

func TestFrozenCriteria(t *testing.T) {
	tracePath := "data/scale-10k.csv"
	repeatPath := "data/scale-10k-repeat.csv"
	trace, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile(repeatPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(trace)
	const wantTraceSHA = "bfce117b874d5043b25a06d3ab7c732628f001bf8ca56e866a490907f6047e23"
	if got := hex.EncodeToString(sum[:]); got != wantTraceSHA {
		t.Fatalf("trace CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	if string(trace) != string(repeat) {
		t.Fatal("H3 failed: the two deterministic trace CSVs differ")
	}

	rows := readCSV(t, tracePath)
	if len(rows) != 3 {
		t.Fatalf("trace rows = %d, want 3 including header", len(rows))
	}
	wantHeader := []string{
		"cards", "pods", "cards_per_node", "ticks", "arrival_ticks",
		"declared_started", "declared_startup_failures",
		"gate_started", "gate_startup_failures",
		"scored_started", "scored_startup_failures",
		"scored_place_ticks_p50", "scored_place_ticks_p95",
		"scored_slice_peak_pct", "scored_mem_peak_pct",
		"scored_cards_peak", "scored_pods_per_card",
		"scored_stale_pp", "scored_cumulative_pp",
	}
	checkHeader(t, rows[0], wantHeader)
	wantCards := []string{"1000", "10000"}
	for i, want := range wantCards {
		row := rows[i+1]
		if len(row) != len(wantHeader) {
			t.Fatalf("trace row %d has %d columns", i+1, len(row))
		}
		if row[0] != want {
			t.Fatalf("trace row %d cards = %q, want %q", i+1, row[0], want)
		}
		if row[1] != "1000" || row[2] != "8" || row[3] != "60" || row[4] != "20" {
			t.Fatalf("trace row %d fixed inputs changed: %v", i+1, row[:5])
		}
		gateStarted, err := strconv.Atoi(row[7])
		if err != nil {
			t.Fatal(err)
		}
		gateFailures, err := strconv.Atoi(row[8])
		if err != nil {
			t.Fatal(err)
		}
		if gateStarted < 950 || gateFailures != 0 {
			t.Fatalf("H1 failed at %s cards: started=%d failures=%d", want, gateStarted, gateFailures)
		}
		if row[7] != "1000" || row[8] != "0" {
			t.Fatalf("pinned gate result at %s cards = %s/%s, want 1000/0", want, row[7], row[8])
		}
	}

	for _, name := range []string{"data/scale-10k-latency-run1.csv", "data/scale-10k-latency-run2.csv"} {
		latency := readCSV(t, name)
		if len(latency) != 4 {
			t.Fatalf("%s rows = %d, want 4 including header", name, len(latency))
		}
		wantLatencyHeader := []string{
			"run", "cards", "tenants", "path", "samples",
			"decision_p50_ns", "decision_p99_ns",
			"heap_alloc_bytes", "heap_sys_bytes",
			"go_version", "goos", "goarch", "cpu",
		}
		checkHeader(t, latency[0], wantLatencyHeader)
		paths := map[string]bool{}
		for _, row := range latency[1:] {
			if len(row) != len(wantLatencyHeader) {
				t.Fatalf("%s row has %d columns", name, len(row))
			}
			paths[row[3]] = true
			if row[1] != "10000" || row[2] != "1000" || row[4] != "500" {
				t.Fatalf("%s fixed latency inputs changed: %v", name, row[:5])
			}
			for _, col := range []int{7, 8, 9, 10, 11, 12} {
				if row[col] == "" {
					t.Fatalf("%s row %v is missing column %s", name, row, wantLatencyHeader[col])
				}
			}
			p50, err := strconv.ParseFloat(row[5], 64)
			if err != nil {
				t.Fatal(err)
			}
			p99, err := strconv.ParseFloat(row[6], 64)
			if err != nil {
				t.Fatal(err)
			}
			if row[3] == "gate" || row[3] == "scored" {
				if p50 > 25e6 || p99 > 100e6 {
					t.Fatalf("H2 failed in %s %s: p50=%v p99=%v", name, row[3], p50, p99)
				}
			}
		}
		for _, want := range []string{"declared", "gate", "scored"} {
			if !paths[want] {
				t.Fatalf("%s missing path %s", name, want)
			}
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
