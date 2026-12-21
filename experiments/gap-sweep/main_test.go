package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"testing"
)

const frozenSHA = "b52f9026bd3235b138193d4f4cf786dc15984d099e3acd9906d18e5620d1f7ac"

func TestFrozenCriteria(t *testing.T) {
	data, err := os.ReadFile("data/gap-sweep.csv")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != frozenSHA {
		t.Fatalf("CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}

	records, header := readCSV(t, "data/gap-sweep.csv")
	if len(records) != 61 {
		t.Fatalf("records = %d, want 61 including header (60 cells)", len(records))
	}
	checkHeader(t, header, wantHeader)
	if len(records[0]) != 47 {
		t.Fatalf("header columns = %d, want 47", len(records[0]))
	}

	rows := make(map[string]map[string]string, 60)
	ordered := make([]map[string]string, 0, 60)
	loads := []string{"light", "medium", "tight"}
	gaps := []int{0, 5, 10, 20, 25}
	margins := []int{0, 64, 128, 256}
	wantHidden := map[int]string{0: "0", 5: "205", 10: "410", 20: "819", 25: "1024"}
	index := 1
	for _, load := range loads {
		for _, gap := range gaps {
			for _, margin := range margins {
				record := records[index]
				index++
				if len(record) != len(header) {
					t.Fatalf("row %v has %d columns, want %d", record, len(record), len(header))
				}
				row := make(map[string]string, len(header))
				for i, name := range header {
					row[name] = record[i]
				}
				key := fmt.Sprintf("%s/%d/%d", load, gap, margin)
				if _, exists := rows[key]; exists {
					t.Fatalf("duplicate cell %s", key)
				}
				rows[key] = row
				ordered = append(ordered, row)
				if row["load"] != load || row["gap_pct"] != strconv.Itoa(gap) || row["margin_mib"] != strconv.FormatInt(int64(margin), 10) {
					t.Fatalf("row order mismatch at %s: got %s/%s/%s", key, row["load"], row["gap_pct"], row["margin_mib"])
				}
				if row["hidden_mib"] != wantHidden[gap] {
					t.Fatalf("%s hidden_mib = %s, want %s", key, row["hidden_mib"], wantHidden[gap])
				}
				if row["seeds"] != "20" {
					t.Fatalf("%s seeds = %s, want 20", key, row["seeds"])
				}
				for _, arm := range []string{"declared_only", "gate", "gate_scored"} {
					if got := row[arm+"_wait_seeds"]; got != "20" {
						t.Fatalf("%s %s_wait_seeds = %s, want 20", key, arm, got)
					}
				}
				for name, value := range row {
					if name == "gate_avoided_failed_binds_pct" || name == "gate_scored_avoided_failed_binds_pct" {
						continue
					}
					if value == "" && name != "load" {
						t.Fatalf("%s %s is blank", key, name)
					}
				}
			}
		}
	}
	if len(ordered) != 60 {
		t.Fatalf("ordered cells = %d, want 60", len(ordered))
	}
	if len(rows) != 60 {
		t.Fatalf("unique cells = %d, want 60", len(rows))
	}

	// V2: declared-only is margin-independent for a fixed load and gap.
	declaredColumns := []string{
		"declared_only_started", "declared_only_attempts",
		"declared_only_startup_failure_attempts", "declared_only_startup_failed_pods",
		"declared_only_unsafe_admits", "declared_only_completed",
		"declared_only_deadline_misses", "declared_only_wait_p50_ticks",
		"declared_only_wait_p95_ticks", "declared_only_wait_seeds",
	}
	for _, load := range loads {
		for _, gap := range gaps {
			base := rows[fmt.Sprintf("%s/%d/0", load, gap)]
			for _, margin := range margins[1:] {
				other := rows[fmt.Sprintf("%s/%d/%d", load, gap, margin)]
				for _, column := range declaredColumns {
					if base[column] != other[column] {
						t.Fatalf("declared-only %s differs at %s/%d margins 0 and %d: %q vs %q",
							column, load, gap, margin, base[column], other[column])
					}
				}
			}
		}
	}

	// H1: gap exposure on the ordered points 0 < 5 < 10 < 20.
	wantH1 := map[string][]string{
		"light":  {"0", "4472", "12691", "38124", "38124"},
		"medium": {"0", "16790", "40056", "88291", "88291"},
		"tight":  {"0", "45017", "100832", "197153", "197153"},
	}
	for _, load := range loads {
		got := make([]string, len(gaps))
		for i, gap := range gaps {
			got[i] = rows[fmt.Sprintf("%s/%d/0", load, gap)]["declared_only_startup_failure_attempts"]
		}
		for i := range wantH1[load] {
			if got[i] != wantH1[load][i] {
				t.Fatalf("H1 %s failure attempts = %v, want %v", load, got, wantH1[load])
			}
		}
		values := make([]int, len(gaps))
		for i, raw := range got {
			values[i] = atoi(t, raw)
		}
		if values[0] >= values[1] || values[1] >= values[2] || values[2] >= values[3] || values[3] <= 0 {
			t.Fatalf("H1 failed for %s: %v", load, values)
		}
		if values[3] != values[4] {
			t.Fatalf("H1 extended gap 25 novelty changed for %s: %v", load, values)
		}
	}

	// H2: gate safety and exact reject partition.
	for _, row := range ordered {
		for _, arm := range []string{"gate", "gate_scored"} {
			for _, column := range []string{"startup_failure_attempts", "startup_failed_pods", "unsafe_admits", "other_rejects"} {
				if got := row[arm+"_"+column]; got != "0" {
					t.Fatalf("H2 failed: %s %s = %s", row["load"]+"/"+row["gap_pct"]+"/"+row["margin_mib"], arm+"_"+column, got)
				}
			}
			attempts := rowInt(t, row, arm+"_attempts")
			started := rowInt(t, row, arm+"_started")
			rejects := rowInt(t, row, arm+"_margin_band_rejects") +
				rowInt(t, row, arm+"_true_shortfall_rejects") +
				rowInt(t, row, arm+"_slice_rejects") +
				rowInt(t, row, arm+"_other_rejects")
			if attempts-started != rejects {
				t.Fatalf("H2 partition failed at %s/%s/%s %s: attempts-started=%d rejects=%d",
					row["load"], row["gap_pct"], row["margin_mib"], arm, attempts-started, rejects)
			}
		}
	}

	// H3: avoided failed binds.
	positiveDenominator := 0
	for _, row := range ordered {
		declaredFailures := rowInt(t, row, "declared_only_startup_failure_attempts")
		if declaredFailures == 0 {
			if row["gate_avoided_failed_binds"] != "0" || row["gate_scored_avoided_failed_binds"] != "0" {
				t.Fatalf("H3 zero denominator but nonzero avoided at %s/%s/%s", row["load"], row["gap_pct"], row["margin_mib"])
			}
			if row["gate_avoided_failed_binds_pct"] != "" || row["gate_scored_avoided_failed_binds_pct"] != "" {
				t.Fatalf("H3 blank percentage expected at %s/%s/%s", row["load"], row["gap_pct"], row["margin_mib"])
			}
			continue
		}
		positiveDenominator++
		for _, arm := range []string{"gate", "gate_scored"} {
			avoided := rowInt(t, row, arm+"_avoided_failed_binds")
			if avoided != declaredFailures || avoided < 0 {
				t.Fatalf("H3 failed: %s %s avoided=%d declared=%d", row["load"]+"/"+row["gap_pct"]+"/"+row["margin_mib"], arm, avoided, declaredFailures)
			}
			pct := row[arm+"_avoided_failed_binds_pct"]
			if pct != "100.000" {
				t.Fatalf("H3 failed: %s %s avoided_pct=%q", row["load"]+"/"+row["gap_pct"]+"/"+row["margin_mib"], arm, pct)
			}
			if floatValue(t, pct) < 95 {
				t.Fatalf("H3 failed: %s %s avoided_pct=%s < 95", row["load"]+"/"+row["gap_pct"]+"/"+row["margin_mib"], arm, pct)
			}
		}
	}
	if positiveDenominator != 48 {
		t.Fatalf("H3 positive-denominator cells = %d, want 48", positiveDenominator)
	}

	// H4: margin monotonicity and strict start loss.
	for _, arm := range []string{"gate", "gate_scored"} {
		strictPairs := map[string]string{}
		for _, load := range loads {
			for _, gap := range gaps {
				values := make([]int, len(margins))
				for i, margin := range margins {
					values[i] = rowInt(t, rows[fmt.Sprintf("%s/%d/%d", load, gap, margin)], arm+"_started")
				}
				for i := 0; i < len(values)-1; i++ {
					if values[i] < values[i+1] {
						t.Fatalf("H4a failed: %s %s margin %d started %d < margin %d started %d",
							arm, load, margins[i], values[i], margins[i+1], values[i+1])
					}
				}
				if values[len(values)-1] < values[0] {
					strictPairs[fmt.Sprintf("%s/%d", load, gap)] = fmt.Sprintf("%d->%d", values[0], values[len(values)-1])
				}
			}
		}
		if len(strictPairs) != 2 {
			t.Fatalf("H4b %s strict-loss pairs = %v, want 2", arm, strictPairs)
		}
		wantValue := "12000->11770"
		if arm == "gate_scored" {
			wantValue = "12000->11791"
		}
		for _, key := range []string{"tight/20", "tight/25"} {
			if got := strictPairs[key]; got != wantValue {
				t.Fatalf("H4b %s %s = %s, want %s", arm, key, got, wantValue)
			}
		}
	}

	// H5 and H6: negative results retained and pinned.
	completionViolations := map[string]int{}
	deadlineViolations := map[string]int{}
	for _, row := range ordered {
		key := row["load"] + "/" + row["gap_pct"] + "/" + row["margin_mib"]
		declaredCompleted := rowInt(t, row, "declared_only_completed")
		declaredMisses := rowInt(t, row, "declared_only_deadline_misses")
		for _, arm := range []string{"gate", "gate_scored"} {
			if rowInt(t, row, arm+"_completed") < declaredCompleted {
				completionViolations[arm]++
			}
			if rowInt(t, row, arm+"_deadline_misses") > declaredMisses {
				deadlineViolations[arm]++
			}
		}
		if key == "tight/20/256" {
			if rowInt(t, row, "declared_only_completed") != 11519 || rowInt(t, row, "gate_completed") != 10778 ||
				rowInt(t, row, "gate_scored_completed") != 10783 {
				t.Fatalf("H5 tight/20/256 completion = declared %s gate %s scored %s",
					row["declared_only_completed"], row["gate_completed"], row["gate_scored_completed"])
			}
			if rowInt(t, row, "declared_only_deadline_misses") != 3441 || rowInt(t, row, "gate_deadline_misses") != 4314 ||
				rowInt(t, row, "gate_scored_deadline_misses") != 4370 {
				t.Fatalf("H6 tight/20/256 misses = declared %s gate %s scored %s",
					row["declared_only_deadline_misses"], row["gate_deadline_misses"], row["gate_scored_deadline_misses"])
			}
		}
		if key == "tight/0/0" {
			if rowInt(t, row, "gate_scored_deadline_misses") != 146 || rowInt(t, row, "declared_only_deadline_misses") != 142 {
				t.Fatalf("H6 tight/0/0 misses = declared %s scored %s",
					row["declared_only_deadline_misses"], row["gate_scored_deadline_misses"])
			}
		}
	}
	if completionViolations["gate"] != 9 || completionViolations["gate_scored"] != 11 {
		t.Fatalf("H5 violation counts = %+v, want gate 9 gate_scored 11", completionViolations)
	}
	if deadlineViolations["gate"] != 16 || deadlineViolations["gate_scored"] != 20 {
		t.Fatalf("H6 violation counts = %+v, want gate 16 gate_scored 20", deadlineViolations)
	}

	checkCell(t, rows, "light/0/0", map[string]string{
		"declared_only_started":                  "12000",
		"declared_only_startup_failure_attempts": "0",
		"declared_only_wait_p50_ticks":           "0.300",
		"declared_only_wait_p95_ticks":           "1.650",
		"gate_started":                           "12000",
		"gate_attempts":                          "19096",
		"gate_margin_band_rejects":               "0",
		"gate_true_shortfall_rejects":            "7096",
		"gate_scored_true_shortfall_rejects":     "6945",
		"gate_avoided_failed_binds":              "0",
		"gate_avoided_failed_binds_pct":          "",
		"gate_scored_avoided_failed_binds":       "0",
		"gate_scored_avoided_failed_binds_pct":   "",
	})
	checkCell(t, rows, "light/5/128", map[string]string{
		"declared_only_startup_failure_attempts": "4472",
		"declared_only_startup_failed_pods":      "3218",
		"declared_only_unsafe_admits":            "11685",
		"declared_only_completed":                "12000",
		"declared_only_deadline_misses":          "0",
		"gate_attempts":                          "30918",
		"gate_margin_band_rejects":               "6768",
		"gate_true_shortfall_rejects":            "12150",
		"gate_completed":                         "12000",
		"gate_deadline_misses":                   "0",
		"gate_wait_p50_ticks":                    "1.550",
		"gate_wait_p95_ticks":                    "4.000",
		"gate_scored_margin_band_rejects":        "6854",
		"gate_scored_true_shortfall_rejects":     "11609",
		"gate_scored_wait_p95_ticks":             "4.050",
		"gate_avoided_failed_binds":              "4472",
		"gate_avoided_failed_binds_pct":          "100.000",
		"gate_scored_avoided_failed_binds":       "4472",
		"gate_scored_avoided_failed_binds_pct":   "100.000",
	})
	checkCell(t, rows, "medium/10/256", map[string]string{
		"declared_only_startup_failure_attempts": "40056",
		"declared_only_startup_failed_pods":      "7638",
		"declared_only_unsafe_admits":            "49818",
		"gate_margin_band_rejects":               "25001",
		"gate_true_shortfall_rejects":            "47276",
		"gate_wait_p50_ticks":                    "5.800",
		"gate_wait_p95_ticks":                    "13.200",
		"gate_scored_margin_band_rejects":        "25035",
		"gate_scored_completed":                  "12000",
		"gate_avoided_failed_binds":              "40056",
		"gate_avoided_failed_binds_pct":          "100.000",
	})
	checkCell(t, rows, "tight/0/128", map[string]string{
		"declared_only_deadline_misses": "142",
		"gate_margin_band_rejects":      "45017",
		"gate_true_shortfall_rejects":   "87703",
		"gate_deadline_misses":          "542",
		"gate_wait_p50_ticks":           "10.800",
		"gate_wait_p95_ticks":           "23.100",
		"gate_scored_deadline_misses":   "553",
	})
	checkCell(t, rows, "tight/20/256", map[string]string{
		"declared_only_started":                  "12000",
		"declared_only_startup_failure_attempts": "197153",
		"declared_only_startup_failed_pods":      "10683",
		"declared_only_unsafe_admits":            "208054",
		"declared_only_completed":                "11519",
		"declared_only_deadline_misses":          "3441",
		"declared_only_wait_p50_ticks":           "16.100",
		"declared_only_wait_p95_ticks":           "33.750",
		"gate_started":                           "11770",
		"gate_attempts":                          "236483",
		"gate_margin_band_rejects":               "76646",
		"gate_true_shortfall_rejects":            "148067",
		"gate_completed":                         "10778",
		"gate_deadline_misses":                   "4314",
		"gate_wait_p50_ticks":                    "18.000",
		"gate_wait_p95_ticks":                    "37.600",
		"gate_scored_started":                    "11791",
		"gate_scored_attempts":                   "236793",
		"gate_scored_margin_band_rejects":        "76372",
		"gate_scored_true_shortfall_rejects":     "148630",
		"gate_scored_completed":                  "10783",
		"gate_scored_deadline_misses":            "4370",
		"gate_scored_wait_p50_ticks":             "18.000",
		"gate_scored_wait_p95_ticks":             "37.700",
		"gate_avoided_failed_binds":              "197153",
		"gate_avoided_failed_binds_pct":          "100.000",
		"gate_scored_avoided_failed_binds":       "197153",
		"gate_scored_avoided_failed_binds_pct":   "100.000",
	})
	checkCell(t, rows, "tight/25/64", map[string]string{
		"declared_only_startup_failure_attempts": "197153",
		"gate_started":                           "11770",
		"gate_attempts":                          "236483",
		"gate_margin_band_rejects":               "76646",
		"gate_true_shortfall_rejects":            "148067",
		"gate_completed":                         "10778",
		"gate_deadline_misses":                   "4314",
		"gate_scored_started":                    "11791",
		"gate_scored_completed":                  "10783",
		"gate_scored_deadline_misses":            "4370",
	})
}

func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	base, err := os.ReadFile("data/gap-sweep.csv")
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile("data/gap-sweep-repeat.csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{"data/gap-sweep.csv", base},
		{"data/gap-sweep-repeat.csv", repeat},
	} {
		sum := sha256.Sum256(file.data)
		if got := hex.EncodeToString(sum[:]); got != frozenSHA {
			t.Fatalf("%s SHA-256 = %s; want %s", file.path, got, frozenSHA)
		}
	}
	if !bytes.Equal(base, repeat) {
		t.Fatal("H7 failed: frozen CSV and repeat CSV differ")
	}
}

var wantHeader = []string{
	"load", "gap_pct", "hidden_mib", "margin_mib", "seeds",
	"declared_only_started", "declared_only_attempts",
	"declared_only_startup_failure_attempts", "declared_only_startup_failed_pods",
	"declared_only_unsafe_admits", "declared_only_completed",
	"declared_only_deadline_misses", "declared_only_wait_p50_ticks",
	"declared_only_wait_p95_ticks", "declared_only_wait_seeds",
	"gate_started", "gate_attempts", "gate_startup_failure_attempts",
	"gate_startup_failed_pods", "gate_unsafe_admits", "gate_margin_band_rejects",
	"gate_true_shortfall_rejects", "gate_slice_rejects", "gate_other_rejects",
	"gate_completed", "gate_deadline_misses", "gate_wait_p50_ticks",
	"gate_wait_p95_ticks", "gate_wait_seeds",
	"gate_scored_started", "gate_scored_attempts",
	"gate_scored_startup_failure_attempts", "gate_scored_startup_failed_pods",
	"gate_scored_unsafe_admits", "gate_scored_margin_band_rejects",
	"gate_scored_true_shortfall_rejects", "gate_scored_slice_rejects",
	"gate_scored_other_rejects", "gate_scored_completed",
	"gate_scored_deadline_misses", "gate_scored_wait_p50_ticks",
	"gate_scored_wait_p95_ticks", "gate_scored_wait_seeds",
	"gate_avoided_failed_binds", "gate_avoided_failed_binds_pct",
	"gate_scored_avoided_failed_binds", "gate_scored_avoided_failed_binds_pct",
}

func readCSV(t *testing.T, path string) ([][]string, []string) {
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
	if len(records) == 0 {
		t.Fatal("CSV has no header")
	}
	return records, records[0]
}

func checkHeader(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("header has %d columns, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("header[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func checkCell(t *testing.T, rows map[string]map[string]string, key string, want map[string]string) {
	t.Helper()
	row, ok := rows[key]
	if !ok {
		t.Fatalf("missing cell %s", key)
	}
	for column, expected := range want {
		if got := row[column]; got != expected {
			t.Fatalf("%s %s = %q, want %q", key, column, got, expected)
		}
	}
}

func rowInt(t *testing.T, row map[string]string, column string) int {
	t.Helper()
	raw, ok := row[column]
	if !ok {
		t.Fatalf("missing column %q", column)
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("%s = %q: %v", column, raw, err)
	}
	return value
}

func floatValue(t *testing.T, raw string) float64 {
	t.Helper()
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("float %q: %v", raw, err)
	}
	return value
}

func atoi(t *testing.T, raw string) int {
	t.Helper()
	value, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("integer %q: %v", raw, err)
	}
	return value
}
