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

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
)

const frozenCSVSHA256 = "7cb42ff67895f422a44d8b6b6b4bbe75ace769cd434fc8ddf14c1f877354b56f"

func TestFrozenCriteria(t *testing.T) {
	dataPath := filepath.Join("data", "recovery-comparison.csv")
	data, err := os.ReadFile(dataPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
		t.Fatalf("CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	records := readCSV(t, dataPath)
	if len(records) != 241 {
		t.Fatalf("rows = %d, want 241 including header", len(records))
	}
	if !reflect.DeepEqual(records[0], csvHeader) {
		t.Fatalf("header = %v, want %v", records[0], csvHeader)
	}
	rows := parseRows(t, records[1:])
	if len(rows) != 240 {
		t.Fatalf("data rows = %d, want 240", len(rows))
	}
	loads := map[string]bool{"light": true, "medium": true, "heavy": true}
	arms := map[string]bool{
		"declared_only": true, "posthoc_reclaim": true, "gate": true, "gate_contract": true,
	}
	seen := make(map[string]bool, 240)
	for _, row := range rows {
		if !loads[row.Load] || !arms[row.Arm] {
			t.Fatalf("unknown load or arm: %s/%s", row.Load, row.Arm)
		}
		if row.Seed < 1 || row.Seed > 20 {
			t.Fatalf("bad seed %d", row.Seed)
		}
		key := row.Load + "/" + strconv.FormatInt(row.Seed, 10) + "/" + row.Arm
		if seen[key] {
			t.Fatalf("duplicate cell %s", key)
		}
		seen[key] = true
		if row.DuplicateDeviceOrPrematureReleaseViolations != row.DuplicateDeviceViolations+row.PrematureReleaseViolations {
			t.Fatalf("%s combined violations = %d, want %d", key, row.DuplicateDeviceOrPrematureReleaseViolations, row.DuplicateDeviceViolations+row.PrematureReleaseViolations)
		}
		if row.Completed > row.Started {
			t.Fatalf("%s completed = %d exceeds started = %d", key, row.Completed, row.Started)
		}
		switch row.Load {
		case "light":
			if row.Started > 80 {
				t.Fatalf("%s started = %d, want <= 80", key, row.Started)
			}
		case "medium":
			if row.Started > 140 {
				t.Fatalf("%s started = %d, want <= 140", key, row.Started)
			}
		case "heavy":
			if row.Started > 200 {
				t.Fatalf("%s started = %d, want <= 200", key, row.Started)
			}
		}
		if row.Arm != "posthoc_reclaim" && (row.RecoveryEvents != 0 || row.RecoveryLatencyTicks != 0) {
			t.Fatalf("%s non-posthoc recovery = %d/%d, want 0/0", key, row.RecoveryEvents, row.RecoveryLatencyTicks)
		}
	}
	if len(seen) != 240 {
		t.Fatalf("unique cells = %d, want 240", len(seen))
	}

	byCell := make(map[string]rawRow, len(rows))
	for _, row := range rows {
		key := row.Load + "/" + strconv.FormatInt(row.Seed, 10) + "/" + row.Arm
		byCell[key] = row
	}
	pins := []rawRow{
		{
			Load: "light", Seed: 1, Arm: "declared_only",
			Started: 80, StartupFailures: 40, UnsafeOccupancyCardTicks: 9,
			RecoveryEvents: 0, RecoveryLatencyTicks: 0, CapacityReturnedMiB: 108544,
			UtilizationPercent: 38.568, Completed: 80, DeadlineMisses: 0, WaitingPodTicks: 140,
			DuplicateDeviceViolations: 48, PrematureReleaseViolations: 80,
			DuplicateDeviceOrPrematureReleaseViolations: 128,
		},
		{
			Load: "light", Seed: 1, Arm: "gate_contract",
			Started: 80, StartupFailures: 0, UnsafeOccupancyCardTicks: 0,
			RecoveryEvents: 0, RecoveryLatencyTicks: 0, CapacityReturnedMiB: 108544,
			UtilizationPercent: 38.568, Completed: 80, DeadlineMisses: 0, WaitingPodTicks: 449,
			DuplicateDeviceViolations: 0, PrematureReleaseViolations: 0,
			DuplicateDeviceOrPrematureReleaseViolations: 0,
		},
		{
			Load: "light", Seed: 20, Arm: "posthoc_reclaim",
			Started: 80, StartupFailures: 21, UnsafeOccupancyCardTicks: 3,
			RecoveryEvents: 1, RecoveryLatencyTicks: 2, CapacityReturnedMiB: 105472,
			UtilizationPercent: 35.339, Completed: 79, DeadlineMisses: 1, WaitingPodTicks: 58,
			DuplicateDeviceViolations: 47, PrematureReleaseViolations: 80,
			DuplicateDeviceOrPrematureReleaseViolations: 127,
		},
		{
			Load: "medium", Seed: 1, Arm: "posthoc_reclaim",
			Started: 140, StartupFailures: 256, UnsafeOccupancyCardTicks: 18,
			RecoveryEvents: 1, RecoveryLatencyTicks: 3, CapacityReturnedMiB: 172032,
			UtilizationPercent: 85.938, Completed: 134, DeadlineMisses: 17, WaitingPodTicks: 1833,
			DuplicateDeviceViolations: 103, PrematureReleaseViolations: 135,
			DuplicateDeviceOrPrematureReleaseViolations: 238,
		},
		{
			Load: "medium", Seed: 1, Arm: "gate",
			Started: 134, StartupFailures: 0, UnsafeOccupancyCardTicks: 0,
			RecoveryEvents: 0, RecoveryLatencyTicks: 0, CapacityReturnedMiB: 151552,
			UtilizationPercent: 77.118, Completed: 124, DeadlineMisses: 35, WaitingPodTicks: 2306,
			DuplicateDeviceViolations: 99, PrematureReleaseViolations: 124,
			DuplicateDeviceOrPrematureReleaseViolations: 223,
		},
		{
			Load: "medium", Seed: 1, Arm: "gate_contract",
			Started: 117, StartupFailures: 0, UnsafeOccupancyCardTicks: 0,
			RecoveryEvents: 0, RecoveryLatencyTicks: 0, CapacityReturnedMiB: 118272,
			UtilizationPercent: 63.403, Completed: 108, DeadlineMisses: 52, WaitingPodTicks: 2974,
			DuplicateDeviceViolations: 0, PrematureReleaseViolations: 0,
			DuplicateDeviceOrPrematureReleaseViolations: 0,
		},
		{
			Load: "heavy", Seed: 1, Arm: "gate",
			Started: 108, StartupFailures: 0, UnsafeOccupancyCardTicks: 0,
			RecoveryEvents: 0, RecoveryLatencyTicks: 0, CapacityReturnedMiB: 98304,
			UtilizationPercent: 82.031, Completed: 95, DeadlineMisses: 129, WaitingPodTicks: 6552,
			DuplicateDeviceViolations: 78, PrematureReleaseViolations: 95,
			DuplicateDeviceOrPrematureReleaseViolations: 173,
		},
		{
			Load: "heavy", Seed: 20, Arm: "posthoc_reclaim",
			Started: 128, StartupFailures: 1114, UnsafeOccupancyCardTicks: 16,
			RecoveryEvents: 1, RecoveryLatencyTicks: 3, CapacityReturnedMiB: 131072,
			UtilizationPercent: 94.427, Completed: 114, DeadlineMisses: 121, WaitingPodTicks: 6101,
			DuplicateDeviceViolations: 90, PrematureReleaseViolations: 115,
			DuplicateDeviceOrPrematureReleaseViolations: 205,
		},
	}
	for _, pin := range pins {
		key := pin.Load + "/" + strconv.FormatInt(pin.Seed, 10) + "/" + pin.Arm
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

	wantTotals := map[string]map[string]int{
		"startup_failures": {
			"declared_only": 32785, "posthoc_reclaim": 33147, "gate": 0, "gate_contract": 0,
		},
		"unsafe_occupancy_card_ticks": {
			"declared_only": 924, "posthoc_reclaim": 849, "gate": 0, "gate_contract": 0,
		},
		"recovery_events": {
			"declared_only": 0, "posthoc_reclaim": 56, "gate": 0, "gate_contract": 0,
		},
		"recovery_latency_ticks": {
			"declared_only": 0, "posthoc_reclaim": 151, "gate": 0, "gate_contract": 0,
		},
		"completed": {
			"declared_only": 6581, "posthoc_reclaim": 6542, "gate": 6195, "gate_contract": 5463,
		},
		"deadline_misses": {
			"declared_only": 2633, "posthoc_reclaim": 2673, "gate": 3106, "gate_contract": 3815,
		},
		"duplicate_device_or_premature_release_violations": {
			"declared_only": 11395, "posthoc_reclaim": 11439, "gate": 10917, "gate_contract": 0,
		},
	}
	valueFunctions := map[string]func(rawRow) int{
		"startup_failures":            func(row rawRow) int { return row.StartupFailures },
		"unsafe_occupancy_card_ticks": func(row rawRow) int { return row.UnsafeOccupancyCardTicks },
		"recovery_events":             func(row rawRow) int { return row.RecoveryEvents },
		"recovery_latency_ticks":      func(row rawRow) int { return row.RecoveryLatencyTicks },
		"completed":                   func(row rawRow) int { return row.Completed },
		"deadline_misses":             func(row rawRow) int { return row.DeadlineMisses },
		"duplicate_device_or_premature_release_violations": func(row rawRow) int {
			return row.DuplicateDeviceOrPrematureReleaseViolations
		},
	}
	for metric, armTotals := range wantTotals {
		value := valueFunctions[metric]
		for _, arm := range armNames {
			total := 0
			for _, row := range rows {
				if row.Arm == arm {
					total += value(row)
				}
			}
			if total != armTotals[arm] {
				t.Fatalf("%s total for %s = %d, want %d", metric, arm, total, armTotals[arm])
			}
		}
	}

	if got := sumStartupFailures(rows, "heavy", "declared_only"); got != 25341 {
		t.Fatalf("heavy declared startup failures = %d, want 25341", got)
	}
	if got := sumStartupFailures(rows, "heavy", "posthoc_reclaim"); got != 25528 {
		t.Fatalf("heavy posthoc startup failures = %d, want 25528", got)
	}
	if got := meanUnsafeOccupancy(rows, "light", "posthoc_reclaim"); got != 8.45 {
		t.Fatalf("light posthoc mean unsafe = %f, want 8.45", got)
	}
	if got := meanUnsafeOccupancy(rows, "medium", "posthoc_reclaim"); got != 18.75 {
		t.Fatalf("medium posthoc mean unsafe = %f, want 18.75", got)
	}
	if got := meanUnsafeOccupancy(rows, "heavy", "posthoc_reclaim"); got != 15.25 {
		t.Fatalf("heavy posthoc mean unsafe = %f, want 15.25", got)
	}
	if got := meanUnsafeOccupancy(rows, "light", "declared_only"); got != 9.70 {
		t.Fatalf("light declared mean unsafe = %f, want 9.70", got)
	}
	if got := meanUnsafeOccupancy(rows, "medium", "declared_only"); got != 20.65 {
		t.Fatalf("medium declared mean unsafe = %f, want 20.65", got)
	}
	if got := meanUnsafeOccupancy(rows, "heavy", "declared_only"); got != 15.85 {
		t.Fatalf("heavy declared mean unsafe = %f, want 15.85", got)
	}
	checkFloat(t, "heavy gate mean waiting", meanWaitingPodTicks(rows, "heavy", "gate"), 6446.0)
	checkFloat(t, "heavy gate_contract mean waiting", meanWaitingPodTicks(rows, "heavy", "gate_contract"), 7055.55)
	checkFloat(t, "heavy posthoc mean waiting", meanWaitingPodTicks(rows, "heavy", "posthoc_reclaim"), 6091.1)
	checkFloat(t, "heavy gate_contract mean utilization", meanUtilization(rows, "heavy", "gate_contract"), 64.703)
	checkFloat(t, "heavy declared mean utilization", meanUtilization(rows, "heavy", "declared_only"), 94.055)
}

func TestContractArmZeroViolations(t *testing.T) {
	records := readCSV(t, filepath.Join("data", "recovery-comparison.csv"))
	rows := parseRows(t, records[1:])
	contractRows := 0
	for _, row := range rows {
		if row.Arm != "gate_contract" {
			continue
		}
		contractRows++
		if row.DuplicateDeviceViolations != 0 || row.PrematureReleaseViolations != 0 || row.DuplicateDeviceOrPrematureReleaseViolations != 0 {
			t.Fatalf("contract violation at %s/%d: duplicate=%d premature=%d combined=%d",
				row.Load, row.Seed, row.DuplicateDeviceViolations, row.PrematureReleaseViolations, row.DuplicateDeviceOrPrematureReleaseViolations)
		}
	}
	if contractRows != 60 {
		t.Fatalf("contract rows = %d, want 60", contractRows)
	}
}

func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("data", "recovery-comparison.csv"))
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile(filepath.Join("data", "recovery-comparison-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{"data/recovery-comparison.csv", base},
		{"data/recovery-comparison-repeat.csv", repeat},
	} {
		sum := sha256.Sum256(file.data)
		if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
			t.Fatalf("%s SHA-256 = %s; want %s", file.path, got, frozenCSVSHA256)
		}
	}
	if !bytes.Equal(base, repeat) {
		t.Fatal("frozen CSV and repeat CSV differ")
	}
}

func TestArtifactSidecarMatchesArtifact(t *testing.T) {
	sidecarPath := filepath.Join("data", "recovery-comparison.csv.meta.json")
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
			t.Fatal(err)
		}
		utilization, err := strconv.ParseFloat(record[9], 64)
		if err != nil {
			t.Fatal(err)
		}
		capacityReturned, err := strconv.ParseInt(record[8], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		waitingPodTicks, err := strconv.ParseInt(record[12], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, rawRow{
			Load:                       record[0],
			Seed:                       seed,
			Arm:                        record[2],
			Started:                    atoi(t, record[3]),
			StartupFailures:            atoi(t, record[4]),
			UnsafeOccupancyCardTicks:   atoi(t, record[5]),
			RecoveryEvents:             atoi(t, record[6]),
			RecoveryLatencyTicks:       atoi(t, record[7]),
			CapacityReturnedMiB:        capacityReturned,
			UtilizationPercent:         utilization,
			Completed:                  atoi(t, record[10]),
			DeadlineMisses:             atoi(t, record[11]),
			WaitingPodTicks:            waitingPodTicks,
			DuplicateDeviceViolations:  atoi(t, record[13]),
			PrematureReleaseViolations: atoi(t, record[14]),
			DuplicateDeviceOrPrematureReleaseViolations: atoi(t, record[15]),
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

func sumStartupFailures(rows []rawRow, loadName, arm string) int {
	total := 0
	for _, row := range rows {
		if row.Load == loadName && row.Arm == arm {
			total += row.StartupFailures
		}
	}
	return total
}

func checkFloat(t *testing.T, label string, got, want float64) {
	t.Helper()
	const tolerance = 0.0005
	diff := got - want
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		t.Fatalf("%s = %f, want %f", label, got, want)
	}
}
