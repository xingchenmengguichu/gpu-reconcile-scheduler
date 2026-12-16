package main

import (
	"encoding/csv"
	"os"
	"strconv"
	"testing"
)

var summaryHeader = []string{
	"run", "workers", "pods", "cards", "requests", "status_requests",
	"admit_conflicts", "replays", "errors", "elapsed_ms", "throughput_rps",
	"p50_ms", "p95_ms", "p99_ms", "journal_leases", "journal_live",
	"journal_terminal", "audit_last_sequence", "audit_segments",
	"go_version", "goos", "goarch", "cpu",
}

func readSummary(t *testing.T, path string) map[string]string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("%s has %d rows, want header plus one run", path, len(rows))
	}
	if len(rows[0]) != len(summaryHeader) {
		t.Fatalf("%s header columns = %d, want %d", path, len(rows[0]), len(summaryHeader))
	}
	for i, name := range summaryHeader {
		if rows[0][i] != name {
			t.Fatalf("%s header column %d = %q, want %q", path, i, rows[0][i], name)
		}
	}
	if len(rows[1]) != len(summaryHeader) {
		t.Fatalf("%s data columns = %d, want %d", path, len(rows[1]), len(summaryHeader))
	}
	row := make(map[string]string, len(summaryHeader))
	for i, name := range summaryHeader {
		row[name] = rows[1][i]
	}
	return row
}

func TestEvidenceDataPinned(t *testing.T) {
	for _, tc := range []struct {
		path string
		run  string
	}{
		{"data/admission-load-run1.csv", "1"},
		{"data/admission-load-run2.csv", "2"},
	} {
		row := readSummary(t, tc.path)
		if row["run"] != tc.run || row["workers"] != "16" || row["pods"] != "128" || row["cards"] != "8" {
			t.Fatalf("%s fixed inputs = %+v", tc.path, row)
		}
		intField := func(name string) int {
			value, err := strconv.Atoi(row[name])
			if err != nil {
				t.Fatalf("%s field %s: %v", tc.path, name, err)
			}
			return value
		}
		floatField := func(name string) float64 {
			value, err := strconv.ParseFloat(row[name], 64)
			if err != nil {
				t.Fatalf("%s field %s: %v", tc.path, name, err)
			}
			return value
		}
		if intField("errors") != 0 {
			t.Fatalf("%s errors = %s, want 0", tc.path, row["errors"])
		}
		if intField("replays") != 256 {
			t.Fatalf("%s replays = %s, want 256", tc.path, row["replays"])
		}
		if intField("journal_leases") != 128 || intField("journal_live") != 0 || intField("journal_terminal") != 128 {
			t.Fatalf("%s journal counts = leases %s live %s terminal %s, want 128/0/128",
				tc.path, row["journal_leases"], row["journal_live"], row["journal_terminal"])
		}
		if intField("requests") != intField("status_requests")+5*128+intField("admit_conflicts") {
			t.Fatalf("%s request accounting mismatch: %+v", tc.path, row)
		}
		if intField("audit_last_sequence") < 5*128 {
			t.Fatalf("%s audit_last_sequence = %s, want >= 640", tc.path, row["audit_last_sequence"])
		}
		if intField("audit_segments") < 1 {
			t.Fatalf("%s audit_segments = %s, want >= 1", tc.path, row["audit_segments"])
		}
		if floatField("elapsed_ms") <= 0 || floatField("throughput_rps") <= 0 {
			t.Fatalf("%s elapsed/throughput not positive: %+v", tc.path, row)
		}
		if floatField("p50_ms") > floatField("p95_ms") || floatField("p95_ms") > floatField("p99_ms") {
			t.Fatalf("%s percentiles not ordered: p50=%s p95=%s p99=%s",
				tc.path, row["p50_ms"], row["p95_ms"], row["p99_ms"])
		}
		if row["go_version"] == "" || row["goos"] == "" || row["goarch"] == "" {
			t.Fatalf("%s platform fields missing: %+v", tc.path, row)
		}
	}
}
