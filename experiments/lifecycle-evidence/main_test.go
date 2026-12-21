package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

const frozenCSVSHA256 = "9fe4e7c21ef12600f300afdfa9fa4d175bd849971e5b4a1bb194aa43baf8b3a1"

func TestFrozenCriteria(t *testing.T) {
	dataPath := filepath.Join("data", "lifecycle-evidence.csv")
	data, err := os.ReadFile(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
		t.Fatalf("CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	records := readCSV(t, dataPath)
	if len(records) != 181 {
		t.Fatalf("records = %d, want 181 including header", len(records))
	}
	if !reflect.DeepEqual(records[0], csvHeader) {
		t.Fatalf("header = %v, want %v", records[0], csvHeader)
	}
	rows := parseRows(t, records[1:])
	if len(rows) != 180 {
		t.Fatalf("data rows = %d, want 180", len(rows))
	}

	profiles := map[string]bool{"prompt": true, "delayed": true, "lossy": true}
	arms := map[string]bool{armLegacy: true, armEvidenceGated: true, armTwoPhaseEvict: true}
	seen := make(map[string]bool, 180)
	for _, row := range rows {
		if !profiles[row.Profile] || !arms[row.Arm] {
			t.Fatalf("unknown cell %s/%d/%s", row.Profile, row.Seed, row.Arm)
		}
		if row.Seed < 1 || row.Seed > 20 {
			t.Fatalf("bad seed %d in %s/%s", row.Seed, row.Profile, row.Arm)
		}
		key := cellKey(row.Profile, row.Seed, row.Arm)
		if seen[key] {
			t.Fatalf("duplicate cell %s", key)
		}
		seen[key] = true
		if row.PendingUnchanged != expectedPendingUnchanged {
			t.Fatalf("%s pending_unchanged = %d, want %d", key, row.PendingUnchanged, expectedPendingUnchanged)
		}
		if row.DefaultParity != expectedDefaultParity {
			t.Fatalf("%s default_parity = %d, want %d", key, row.DefaultParity, expectedDefaultParity)
		}
		switch row.Arm {
		case armLegacy:
			if row.RejectedMissingEvidence != 0 {
				t.Fatalf("%s legacy rejected_missing_evidence = %d, want 0", key, row.RejectedMissingEvidence)
			}
			if row.RestartFailClosed != expectedRestartLegacy {
				t.Fatalf("%s restart_fail_closed = %d, want %d", key, row.RestartFailClosed, expectedRestartLegacy)
			}
			if row.PrematureRelease <= 0 || row.DuplicateRebind <= 0 {
				t.Fatalf("%s legacy negative control is vacuous: premature=%d duplicate=%d", key, row.PrematureRelease, row.DuplicateRebind)
			}
			if row.CapacityHeldTicks != 0 || row.EvidenceDelayTicks != 0 {
				t.Fatalf("%s legacy cost counters = %d/%d, want 0/0", key, row.CapacityHeldTicks, row.EvidenceDelayTicks)
			}
		case armEvidenceGated:
			if row.PrematureRelease != 0 || row.DuplicateRebind != 0 {
				t.Fatalf("%s strict violations = %d/%d, want 0/0", key, row.PrematureRelease, row.DuplicateRebind)
			}
			if row.RejectedMissingEvidence < minimumStrictRejections {
				t.Fatalf("%s rejected_missing_evidence = %d, want >= %d", key, row.RejectedMissingEvidence, minimumStrictRejections)
			}
			if row.RestartFailClosed != expectedRestartEvidenceGated {
				t.Fatalf("%s restart_fail_closed = %d, want %d", key, row.RestartFailClosed, expectedRestartEvidenceGated)
			}
			if row.CapacityHeldTicks <= 0 || row.EvidenceDelayTicks <= 0 || row.WaitTicks <= 0 {
				t.Fatalf("%s cost counters are not positive: held=%d delay=%d wait=%d", key, row.CapacityHeldTicks, row.EvidenceDelayTicks, row.WaitTicks)
			}
		case armTwoPhaseEvict:
			if row.PrematureRelease != 0 || row.DuplicateRebind != 0 {
				t.Fatalf("%s two-phase violations = %d/%d, want 0/0", key, row.PrematureRelease, row.DuplicateRebind)
			}
			if row.RejectedMissingEvidence < minimumStrictRejections {
				t.Fatalf("%s rejected_missing_evidence = %d, want >= %d", key, row.RejectedMissingEvidence, minimumStrictRejections)
			}
			if row.RestartFailClosed != expectedRestartTwoPhase {
				t.Fatalf("%s restart_fail_closed = %d, want %d", key, row.RestartFailClosed, expectedRestartTwoPhase)
			}
			if row.CapacityHeldTicks <= 0 || row.EvidenceDelayTicks <= 0 || row.WaitTicks <= 0 {
				t.Fatalf("%s cost counters are not positive: held=%d delay=%d wait=%d", key, row.CapacityHeldTicks, row.EvidenceDelayTicks, row.WaitTicks)
			}
		}
	}
	if len(seen) != 180 {
		t.Fatalf("unique cells = %d, want 180", len(seen))
	}

	byCell := make(map[string]rawRow, len(rows))
	for _, row := range rows {
		byCell[cellKey(row.Profile, row.Seed, row.Arm)] = row
	}
	pins := []rawRow{
		{Profile: "prompt", Seed: 1, Arm: armLegacy, PrematureRelease: 20, DuplicateRebind: 6, RejectedMissingEvidence: 0, PendingUnchanged: 4, CapacityHeldTicks: 0, EvidenceDelayTicks: 0, WaitTicks: 1, Completed: 10, RestartFailClosed: 3, DefaultParity: 4},
		{Profile: "prompt", Seed: 1, Arm: armEvidenceGated, PrematureRelease: 0, DuplicateRebind: 0, RejectedMissingEvidence: 29, PendingUnchanged: 4, CapacityHeldTicks: 46, EvidenceDelayTicks: 16, WaitTicks: 19, Completed: 8, RestartFailClosed: 5, DefaultParity: 4},
		{Profile: "prompt", Seed: 1, Arm: armTwoPhaseEvict, PrematureRelease: 0, DuplicateRebind: 0, RejectedMissingEvidence: 28, PendingUnchanged: 4, CapacityHeldTicks: 46, EvidenceDelayTicks: 16, WaitTicks: 19, Completed: 8, RestartFailClosed: 9, DefaultParity: 4},
		{Profile: "delayed", Seed: 4, Arm: armLegacy, PrematureRelease: 22, DuplicateRebind: 9, RejectedMissingEvidence: 0, PendingUnchanged: 4, CapacityHeldTicks: 0, EvidenceDelayTicks: 0, WaitTicks: 18, Completed: 12, RestartFailClosed: 3, DefaultParity: 4},
		{Profile: "delayed", Seed: 4, Arm: armEvidenceGated, PrematureRelease: 0, DuplicateRebind: 0, RejectedMissingEvidence: 29, PendingUnchanged: 4, CapacityHeldTicks: 60, EvidenceDelayTicks: 26, WaitTicks: 59, Completed: 9, RestartFailClosed: 5, DefaultParity: 4},
		{Profile: "delayed", Seed: 4, Arm: armTwoPhaseEvict, PrematureRelease: 0, DuplicateRebind: 0, RejectedMissingEvidence: 28, PendingUnchanged: 4, CapacityHeldTicks: 60, EvidenceDelayTicks: 26, WaitTicks: 59, Completed: 9, RestartFailClosed: 9, DefaultParity: 4},
		{Profile: "lossy", Seed: 20, Arm: armLegacy, PrematureRelease: 24, DuplicateRebind: 9, RejectedMissingEvidence: 0, PendingUnchanged: 4, CapacityHeldTicks: 0, EvidenceDelayTicks: 0, WaitTicks: 1, Completed: 14, RestartFailClosed: 3, DefaultParity: 4},
		{Profile: "lossy", Seed: 20, Arm: armEvidenceGated, PrematureRelease: 0, DuplicateRebind: 0, RejectedMissingEvidence: 29, PendingUnchanged: 4, CapacityHeldTicks: 88, EvidenceDelayTicks: 48, WaitTicks: 58, Completed: 9, RestartFailClosed: 5, DefaultParity: 4},
		{Profile: "lossy", Seed: 20, Arm: armTwoPhaseEvict, PrematureRelease: 0, DuplicateRebind: 0, RejectedMissingEvidence: 28, PendingUnchanged: 4, CapacityHeldTicks: 88, EvidenceDelayTicks: 48, WaitTicks: 58, Completed: 9, RestartFailClosed: 9, DefaultParity: 4},
	}
	for _, pin := range pins {
		key := cellKey(pin.Profile, pin.Seed, pin.Arm)
		got, ok := byCell[key]
		if !ok {
			t.Fatalf("missing pinned cell %s", key)
		}
		if got != pin {
			t.Fatalf("cell %s = %+v, want %+v", key, got, pin)
		}
	}

	wantVerdicts := []hypothesisVerdict{
		{Name: "H1", Supported: true},
		{Name: "H2", Supported: true},
		{Name: "H3", Supported: true},
		{Name: "H4", Supported: true},
		{Name: "H5", Supported: true},
	}
	if got := evaluateHypotheses(rows); !reflect.DeepEqual(got, wantVerdicts) {
		t.Fatalf("verdicts = %+v, want %+v", got, wantVerdicts)
	}

	totals := map[string]map[string]int{
		armLegacy: {
			"premature_release_violations": 1320,
			"duplicate_rebind_violations":  457,
			"rejected_missing_evidence":    0,
			"pending_unchanged":            240,
			"capacity_held_ticks":          0,
			"evidence_delay_ticks":         0,
			"wait_ticks":                   257,
			"completed":                    720,
			"restart_fail_closed":          180,
			"default_parity":               240,
		},
		armEvidenceGated: {
			"premature_release_violations": 0,
			"duplicate_rebind_violations":  0,
			"rejected_missing_evidence":    1740,
			"pending_unchanged":            240,
			"capacity_held_ticks":          4426,
			"evidence_delay_ticks":         1714,
			"wait_ticks":                   2829,
			"completed":                    516,
			"restart_fail_closed":          300,
			"default_parity":               240,
		},
		armTwoPhaseEvict: {
			"premature_release_violations": 0,
			"duplicate_rebind_violations":  0,
			"rejected_missing_evidence":    1680,
			"pending_unchanged":            240,
			"capacity_held_ticks":          4426,
			"evidence_delay_ticks":         1714,
			"wait_ticks":                   2829,
			"completed":                    516,
			"restart_fail_closed":          540,
			"default_parity":               240,
		},
	}
	valueFunctions := map[string]func(rawRow) int{
		"premature_release_violations": func(row rawRow) int { return row.PrematureRelease },
		"duplicate_rebind_violations":  func(row rawRow) int { return row.DuplicateRebind },
		"rejected_missing_evidence":    func(row rawRow) int { return row.RejectedMissingEvidence },
		"pending_unchanged":            func(row rawRow) int { return row.PendingUnchanged },
		"capacity_held_ticks":          func(row rawRow) int { return row.CapacityHeldTicks },
		"evidence_delay_ticks":         func(row rawRow) int { return row.EvidenceDelayTicks },
		"wait_ticks":                   func(row rawRow) int { return row.WaitTicks },
		"completed":                    func(row rawRow) int { return row.Completed },
		"restart_fail_closed":          func(row rawRow) int { return row.RestartFailClosed },
		"default_parity":               func(row rawRow) int { return row.DefaultParity },
	}
	for arm, armTotals := range totals {
		for metric, want := range armTotals {
			if got := armTotal(rows, arm, valueFunctions[metric]); got != want {
				t.Fatalf("%s total %s = %d, want %d", arm, metric, got, want)
			}
		}
	}

	for _, profile := range []string{"prompt", "delayed", "lossy"} {
		for _, strict := range []string{armEvidenceGated, armTwoPhaseEvict} {
			for seed := int64(1); seed <= 20; seed++ {
				legacy := byCell[cellKey(profile, seed, armLegacy)]
				candidate := byCell[cellKey(profile, seed, strict)]
				if candidate.PrematureRelease >= legacy.PrematureRelease ||
					candidate.DuplicateRebind >= legacy.DuplicateRebind ||
					candidate.CapacityHeldTicks <= legacy.CapacityHeldTicks ||
					candidate.EvidenceDelayTicks <= legacy.EvidenceDelayTicks ||
					candidate.WaitTicks <= legacy.WaitTicks ||
					candidate.Completed >= legacy.Completed {
					t.Fatalf("paired direction mismatch at %s/%d/%s vs legacy: strict=%+v legacy=%+v", profile, seed, strict, candidate, legacy)
				}
			}
		}
	}
}

func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("data", "lifecycle-evidence.csv"))
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile(filepath.Join("data", "lifecycle-evidence-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{"data/lifecycle-evidence.csv", base},
		{"data/lifecycle-evidence-repeat.csv", repeat},
	} {
		sum := sha256.Sum256(file.data)
		if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
			t.Fatalf("%s SHA-256 = %s; want %s", file.path, got, frozenCSVSHA256)
		}
	}
	if !bytes.Equal(base, repeat) {
		t.Fatal("lifecycle-evidence.csv and lifecycle-evidence-repeat.csv differ")
	}
}

func TestRunnerReproducesPinnedCellsAndNegativeControl(t *testing.T) {
	rows := readDataRows(t)
	byCell := make(map[string]rawRow, len(rows))
	for _, row := range rows {
		byCell[cellKey(row.Profile, row.Seed, row.Arm)] = row
	}
	for _, key := range [][3]string{
		{"prompt", "1", armLegacy},
		{"prompt", "1", armEvidenceGated},
		{"prompt", "1", armTwoPhaseEvict},
		{"lossy", "20", armLegacy},
		{"lossy", "20", armEvidenceGated},
		{"lossy", "20", armTwoPhaseEvict},
	} {
		profile, ok := profileByName(key[0])
		if !ok {
			t.Fatalf("unknown profile %q", key[0])
		}
		seed, err := strconv.ParseInt(key[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		got, err := runCell(profile, seed, key[2])
		if err != nil {
			t.Fatalf("runCell(%s, %d, %s): %v", key[0], seed, key[2], err)
		}
		want := byCell[cellKey(key[0], seed, key[2])]
		if got != want {
			t.Fatalf("runCell(%s, %d, %s) = %+v, want %+v", key[0], seed, key[2], got, want)
		}
		if key[2] == armLegacy && (got.PrematureRelease <= 0 || got.DuplicateRebind <= 0) {
			t.Fatalf("legacy negative control is vacuous: %+v", got)
		}
		if key[2] != armLegacy && (got.PrematureRelease != 0 || got.DuplicateRebind != 0 || got.RejectedMissingEvidence < minimumStrictRejections) {
			t.Fatalf("strict arm violated frozen criteria: %+v", got)
		}
	}
}

func readDataRows(t *testing.T) []rawRow {
	t.Helper()
	records := readCSV(t, filepath.Join("data", "lifecycle-evidence.csv"))
	if len(records) < 2 {
		t.Fatal("CSV has no data rows")
	}
	return parseRows(t, records[1:])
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
	if len(records) < 2 {
		t.Fatal("CSV has no data rows")
	}
	return records
}

func parseRows(t *testing.T, records [][]string) []rawRow {
	t.Helper()
	rows := make([]rawRow, 0, len(records))
	for _, record := range records {
		if len(record) != len(csvHeader) {
			t.Fatalf("row has %d columns, want %d: %v", len(record), len(csvHeader), record)
		}
		seed, err := strconv.ParseInt(record[1], 10, 64)
		if err != nil {
			t.Fatalf("seed %q: %v", record[1], err)
		}
		rows = append(rows, rawRow{
			Profile:                 record[0],
			Seed:                    seed,
			Arm:                     record[2],
			PrematureRelease:        atoi(t, record[3]),
			DuplicateRebind:         atoi(t, record[4]),
			RejectedMissingEvidence: atoi(t, record[5]),
			PendingUnchanged:        atoi(t, record[6]),
			CapacityHeldTicks:       atoi(t, record[7]),
			EvidenceDelayTicks:      atoi(t, record[8]),
			WaitTicks:               atoi(t, record[9]),
			Completed:               atoi(t, record[10]),
			RestartFailClosed:       atoi(t, record[11]),
			DefaultParity:           atoi(t, record[12]),
		})
	}
	return rows
}

func atoi(t *testing.T, value string) int {
	t.Helper()
	parsed, err := strconv.Atoi(value)
	if err != nil {
		t.Fatalf("integer %q: %v", value, err)
	}
	return parsed
}

func cellKey(profile string, seed int64, arm string) string {
	return profile + "/" + strconv.FormatInt(seed, 10) + "/" + arm
}

func armTotal(rows []rawRow, arm string, value func(rawRow) int) int {
	total := 0
	for _, row := range rows {
		if row.Arm == arm {
			total += value(row)
		}
	}
	return total
}
