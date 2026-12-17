package main

import (
	"encoding/csv"
	"os"
	"strconv"
	"testing"
)

var summaryHeader = []string{
	"run", "workers", "pods", "cards", "pre_restart_pods", "restarts",
	"downtime_probes", "transport_retries", "requests", "status_requests",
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
		{"data/admission-restart-run1.csv", "1"},
		{"data/admission-restart-run2.csv", "2"},
	} {
		row := readSummary(t, tc.path)
		if row["run"] != tc.run || row["workers"] != "8" || row["pods"] != "64" || row["cards"] != "8" || row["pre_restart_pods"] != "8" {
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
		if intField("restarts") != 2 || intField("downtime_probes") != 2 {
			t.Fatalf("%s restarts/probes = %s/%s, want 2/2", tc.path, row["restarts"], row["downtime_probes"])
		}
		if intField("transport_retries") < 1 {
			t.Fatalf("%s transport_retries = %s, want >= 1 during restart", tc.path, row["transport_retries"])
		}
		if intField("errors") != 0 {
			t.Fatalf("%s errors = %s, want 0", tc.path, row["errors"])
		}
		if intField("status_requests") != 4 {
			t.Fatalf("%s status_requests = %s, want 4", tc.path, row["status_requests"])
		}
		if intField("replays") < 2*64 {
			t.Fatalf("%s replays = %s, want >= 128", tc.path, row["replays"])
		}
		if intField("journal_leases") != 64 || intField("journal_live") != 0 || intField("journal_terminal") != 64 {
			t.Fatalf("%s journal counts = leases %s live %s terminal %s, want 64/0/64",
				tc.path, row["journal_leases"], row["journal_live"], row["journal_terminal"])
		}
		if intField("requests") != intField("status_requests")+5*64+intField("admit_conflicts") {
			t.Fatalf("%s request accounting mismatch: %+v", tc.path, row)
		}
		if intField("audit_last_sequence") < 5*64 {
			t.Fatalf("%s audit_last_sequence = %s, want >= 320", tc.path, row["audit_last_sequence"])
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
		for field, want := range map[string]map[string]string{
			"data/admission-restart-run1.csv": {
				"transport_retries": "138", "requests": "324", "replays": "129",
				"elapsed_ms": "1023.945", "throughput_rps": "316.423",
				"p50_ms": "8.045", "p95_ms": "75.853", "p99_ms": "147.876",
				"audit_last_sequence": "321", "audit_segments": "4",
			},
			"data/admission-restart-run2.csv": {
				"transport_retries": "128", "requests": "324", "replays": "129",
				"elapsed_ms": "1043.884", "throughput_rps": "310.379",
				"p50_ms": "7.325", "p95_ms": "71.522", "p99_ms": "129.479",
				"audit_last_sequence": "321", "audit_segments": "4",
			},
		}[tc.path] {
			if row[field] != want {
				t.Fatalf("%s %s = %q, want %s", tc.path, field, row[field], want)
			}
		}
	}
}
