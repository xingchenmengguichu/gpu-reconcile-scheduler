package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

const frozenCSVSHA256 = "781575105e47ce361a31be6128f14fedeace74ed63f479394f0b312061949e62"

func TestFrozenCriteria(t *testing.T) {
	basePath := filepath.Join("data", "integrated-stress.csv")
	repeatPath := filepath.Join("data", "integrated-stress-repeat.csv")
	baseData, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(baseData)
	if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
		t.Fatalf("CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	repeatData, err := os.ReadFile(repeatPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(baseData, repeatData) {
		t.Fatal("repeat CSV differs byte for byte from base CSV")
	}
	records := readCSV(t, basePath)
	if len(records) != 721 {
		t.Fatalf("rows = %d, want 721 including header", len(records))
	}
	if !reflect.DeepEqual(records[0], csvHeader) {
		t.Fatalf("header = %v, want %v", records[0], csvHeader)
	}
	rows := parseRows(t, records[1:])
	if len(rows) != 720 {
		t.Fatalf("data rows = %d, want 720", len(rows))
	}

	expectedOrder := expectedGridOrder()
	byKey := make(map[string]rawRow, len(rows))
	for index, row := range rows {
		key := cellKey(row)
		if _, duplicate := byKey[key]; duplicate {
			t.Fatalf("duplicate cell %s", key)
		}
		byKey[key] = row
		if got := loadProfileName(row.Load); got != row.Load {
			t.Fatalf("unknown load %q", row.Load)
		}
		if got := gridKey(row); got != expectedOrder[index] {
			t.Fatalf("row %d key = %s, want %s", index, got, expectedOrder[index])
		}
		validateRow(t, row)
	}
	if len(byKey) != 720 {
		t.Fatalf("unique cells = %d, want 720", len(byKey))
	}

	pins := []rawRow{
		{
			Load: "light", StressProfile: "moderate", Seed: 1, Arm: "declared_only",
			Cards: 9, Pods: 90, Ticks: 60,
			NoiseSigmaMiB: 32, NoiseBiasMiB: 16, NoiseRhoPermille: 500, NoiseBoundMiB: 112,
			MarginMiB: 0, MaxAgeMillis: 0, RefreshTicks: 2, HoldBeforeTicks: 2,
			PodGoneEvidenceDelayTicks: 1, UnprepareEvidenceDelayTicks: 2,
			HiddenMemoryMaxMiB: 256, HiddenMemoryStepMiB: 32, HiddenSliceMax: 1,
			Attempts: 90, PlannedBookings: 90, PlanningRejects: 0,
			Started: 90, Completed: 90, DeadlineMisses: 0, DeadlineRejections: 0,
			UnsafeMemoryAccepts: 4, UnsafeSliceAccepts: 23, StaleAccepts: 15, FutureAccepts: 4,
			MissingAccepts: 7, FlaggedAccepts: 3, ExpiredAccepts: 5, MarginBandAccepts: 0,
			PrestartHoldConflicts: 10, PrematureReleaseViolations: 90, DuplicateRebindViolations: 43,
			ActivationGateRejects: 0, BindFailures: 0,
			UnsafeMemoryCardTicks: 8, UnsafeSliceCardTicks: 40,
			WaitingPodTicks: 91, WaitP50Ticks: 0, WaitP95Ticks: 6, UtilizationPercent: 15.544,
			IdleGapMiBticks: 1767232, PrestartHoldMiBticks: 41472, EvidenceHeldMiBticks: 0,
			CapacityHeldMiBticks: 41472, OracleInvariantViolations: 0,
		},
		{
			Load: "tight", StressProfile: "harsh", Seed: 1, Arm: "gate",
			Cards: 4, Pods: 160, Ticks: 60,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, NoiseRhoPermille: 800, NoiseBoundMiB: 224,
			MarginMiB: 512, MaxAgeMillis: 3000, RefreshTicks: 3, HoldBeforeTicks: 3,
			PodGoneEvidenceDelayTicks: 2, UnprepareEvidenceDelayTicks: 4,
			HiddenMemoryMaxMiB: 512, HiddenMemoryStepMiB: 64, HiddenSliceMax: 2,
			Attempts: 1303, PlannedBookings: 102, PlanningRejects: 1201,
			Started: 77, Completed: 77, DeadlineMisses: 83, DeadlineRejections: 83,
			UnsafeMemoryAccepts: 0, UnsafeSliceAccepts: 10, StaleAccepts: 0, FutureAccepts: 0,
			MissingAccepts: 0, FlaggedAccepts: 0, ExpiredAccepts: 0, MarginBandAccepts: 1,
			PrestartHoldConflicts: 77, PrematureReleaseViolations: 77, DuplicateRebindViolations: 56,
			ActivationGateRejects: 25, BindFailures: 0,
			UnsafeMemoryCardTicks: 0, UnsafeSliceCardTicks: 25,
			WaitingPodTicks: 2201, WaitP50Ticks: 12, WaitP95Ticks: 19, UtilizationPercent: 28.363,
			IdleGapMiBticks: 371264, PrestartHoldMiBticks: 203520, EvidenceHeldMiBticks: 0,
			CapacityHeldMiBticks: 203520, OracleInvariantViolations: 0,
		},
		{
			Load: "tight", StressProfile: "harsh", Seed: 1, Arm: "gate_contract_hold_safe_queue",
			Cards: 4, Pods: 160, Ticks: 60,
			NoiseSigmaMiB: 64, NoiseBiasMiB: 32, NoiseRhoPermille: 800, NoiseBoundMiB: 224,
			MarginMiB: 512, MaxAgeMillis: 3000, RefreshTicks: 3, HoldBeforeTicks: 3,
			PodGoneEvidenceDelayTicks: 2, UnprepareEvidenceDelayTicks: 4,
			HiddenMemoryMaxMiB: 512, HiddenMemoryStepMiB: 64, HiddenSliceMax: 2,
			Attempts: 1944, PlannedBookings: 85, PlanningRejects: 1859,
			Started: 62, Completed: 62, DeadlineMisses: 98, DeadlineRejections: 98,
			UnsafeMemoryAccepts: 0, UnsafeSliceAccepts: 6, StaleAccepts: 0, FutureAccepts: 0,
			MissingAccepts: 0, FlaggedAccepts: 0, ExpiredAccepts: 0, MarginBandAccepts: 0,
			PrestartHoldConflicts: 0, PrematureReleaseViolations: 0, DuplicateRebindViolations: 0,
			ActivationGateRejects: 23, BindFailures: 0,
			UnsafeMemoryCardTicks: 0, UnsafeSliceCardTicks: 10,
			WaitingPodTicks: 2502, WaitP50Ticks: 11, WaitP95Ticks: 24, UtilizationPercent: 20.208,
			IdleGapMiBticks: 343424, PrestartHoldMiBticks: 99072, EvidenceHeldMiBticks: 182272,
			CapacityHeldMiBticks: 281344, OracleInvariantViolations: 0,
		},
	}
	for _, pin := range pins {
		key := cellKey(pin)
		got, ok := byKey[key]
		if !ok {
			t.Fatalf("missing pinned cell %s", key)
		}
		if got != pin {
			t.Fatalf("pinned cell %s = %+v, want %+v", key, got, pin)
		}
	}

	cellPins := []struct {
		key    string
		column string
		want   int
	}{
		{"light/moderate/1/declared_only", "unsafe_memory_accepts", 4},
		{"light/moderate/1/gate", "unsafe_memory_accepts", 0},
		{"light/moderate/1/gate_contract", "premature_release_violations", 0},
		{"light/moderate/1/gate_hold_safe", "prestart_hold_conflicts", 0},
		{"light/moderate/1/gate_queue", "duplicate_rebind_violations", 38},
		{"tight/harsh/1/declared_only", "unsafe_memory_accepts", 25},
		{"tight/harsh/1/gate_contract", "evidence_held_mib_ticks", 155648},
		{"tight/harsh/1/gate_hold_safe", "prestart_hold_conflicts", 0},
		{"tight/harsh/1/gate_queue", "deadline_misses", 86},
		{"tight/harsh/1/gate_contract_hold_safe_queue", "capacity_held_mib_ticks", 281344},
	}
	for _, pin := range cellPins {
		row, ok := byKey[pin.key]
		if !ok {
			t.Fatalf("missing cell pin %s", pin.key)
		}
		got := rowValue(t, row, pin.column)
		if got != pin.want {
			t.Fatalf("cell %s column %s = %d, want %d", pin.key, pin.column, got, pin.want)
		}
	}

	armTotals := map[string]map[string]int{
		"unsafe_memory_accepts": {
			"declared_only": 1769, "gate": 0, "gate_contract": 0,
			"gate_hold_safe": 0, "gate_queue": 0, "gate_contract_hold_safe_queue": 0,
		},
		"unsafe_slice_accepts": {
			"declared_only": 3499, "gate": 1746, "gate_contract": 507,
			"gate_hold_safe": 1223, "gate_queue": 1715, "gate_contract_hold_safe_queue": 660,
		},
		"stale_accepts": {
			"declared_only": 2099, "gate": 0, "gate_contract": 0,
			"gate_hold_safe": 0, "gate_queue": 0, "gate_contract_hold_safe_queue": 0,
		},
		"future_accepts": {
			"declared_only": 938, "gate": 0, "gate_contract": 0,
			"gate_hold_safe": 0, "gate_queue": 0, "gate_contract_hold_safe_queue": 0,
		},
		"prestart_hold_conflicts": {
			"declared_only": 7311, "gate": 7220, "gate_contract": 5670,
			"gate_hold_safe": 0, "gate_queue": 7283, "gate_contract_hold_safe_queue": 0,
		},
		"premature_release_violations": {
			"declared_only": 12237, "gate": 10970, "gate_contract": 0,
			"gate_hold_safe": 10300, "gate_queue": 11068, "gate_contract_hold_safe_queue": 0,
		},
		"duplicate_rebind_violations": {
			"declared_only": 9071, "gate": 6650, "gate_contract": 0,
			"gate_hold_safe": 4698, "gate_queue": 6743, "gate_contract_hold_safe_queue": 0,
		},
		"evidence_held_mib_ticks": {
			"declared_only": 0, "gate": 0, "gate_contract": 21092864,
			"gate_hold_safe": 0, "gate_queue": 0, "gate_contract_hold_safe_queue": 22582272,
		},
		"capacity_held_mib_ticks": {
			"declared_only": 16082176, "gate": 17190144, "gate_contract": 40376832,
			"gate_hold_safe": 13952256, "gate_queue": 17318912, "gate_contract_hold_safe_queue": 34782464,
		},
		"started": {
			"declared_only": 12237, "gate": 10970, "gate_contract": 9251,
			"gate_hold_safe": 10300, "gate_queue": 11068, "gate_contract_hold_safe_queue": 10021,
		},
		"completed": {
			"declared_only": 12237, "gate": 10970, "gate_contract": 9251,
			"gate_hold_safe": 10300, "gate_queue": 11068, "gate_contract_hold_safe_queue": 10021,
		},
		"deadline_misses": {
			"declared_only": 2563, "gate": 3830, "gate_contract": 5549,
			"gate_hold_safe": 4500, "gate_queue": 3732, "gate_contract_hold_safe_queue": 4779,
		},
	}
	for metric, expected := range armTotals {
		for arm, want := range expected {
			total := 0
			for _, row := range rows {
				if row.Arm != arm {
					continue
				}
				total += rowValue(t, row, metric)
			}
			if total != want {
				t.Fatalf("total %s for %s = %d, want %d", metric, arm, total, want)
			}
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

	// Recompute the tight H4 totals and the H5 trade-off totals directly from
	// parsed rows, independently of evaluateHypotheses.
	tightQueueMisses := sumTight(rows, "gate_queue", func(row rawRow) int { return row.DeadlineMisses })
	tightGateMisses := sumTight(rows, "gate", func(row rawRow) int { return row.DeadlineMisses })
	if tightQueueMisses >= tightGateMisses {
		t.Fatalf("H4 tight deadline misses: queue %d should be < gate %d", tightQueueMisses, tightGateMisses)
	}
	tightQueueWaiting := sumTight(rows, "gate_queue", func(row rawRow) int { return int(row.WaitingPodTicks) })
	tightGateWaiting := sumTight(rows, "gate", func(row rawRow) int { return int(row.WaitingPodTicks) })
	if tightQueueWaiting < tightGateWaiting {
		t.Fatalf("H4 wait cost: queue %d should be >= gate %d", tightQueueWaiting, tightGateWaiting)
	}
	if tightGateMisses != 3163 || tightQueueMisses != 3128 {
		t.Fatalf("tight deadline misses gate/queue = %d/%d, want 3163/3128", tightGateMisses, tightQueueMisses)
	}
	if tightGateWaiting != 82733 || tightQueueWaiting != 84291 {
		t.Fatalf("tight waiting gate/queue = %d/%d, want 82733/84291", tightGateWaiting, tightQueueWaiting)
	}
}

func TestOracleNonVacuity(t *testing.T) {
	records := readCSV(t, filepath.Join("data", "integrated-stress.csv"))
	rows := parseRows(t, records[1:])
	totals := map[string]map[string]int{}
	for _, row := range rows {
		if totals[row.Arm] == nil {
			totals[row.Arm] = map[string]int{}
		}
		for _, metric := range []string{
			"started", "deadline_misses", "unsafe_memory_accepts", "unsafe_slice_accepts",
			"stale_accepts", "future_accepts", "prestart_hold_conflicts",
			"premature_release_violations", "duplicate_rebind_violations",
			"evidence_held_mib_ticks", "oracle_invariant_violations",
		} {
			totals[row.Arm][metric] += rowValue(t, row, metric)
		}
	}
	if totals["declared_only"]["unsafe_memory_accepts"] <= 0 {
		t.Fatal("declared_only unsafe_memory_accepts is not positive; oracle is vacuous")
	}
	if totals["declared_only"]["stale_accepts"]+totals["declared_only"]["future_accepts"] <= 0 {
		t.Fatal("declared_only stale/future accepts are not positive; oracle is vacuous")
	}
	for _, arm := range []string{"declared_only", "gate", "gate_hold_safe", "gate_queue"} {
		if totals[arm]["premature_release_violations"] <= 0 {
			t.Fatalf("non-contract arm %s premature releases not positive", arm)
		}
		if totals[arm]["duplicate_rebind_violations"] <= 0 {
			t.Fatalf("non-contract arm %s duplicate rebinds not positive", arm)
		}
	}
	for _, arm := range []string{"declared_only", "gate", "gate_contract", "gate_queue"} {
		if totals[arm]["prestart_hold_conflicts"] <= 0 {
			t.Fatalf("non-hold-safe arm %s pre-start conflicts not positive", arm)
		}
	}
	for _, arm := range []string{"gate_contract", "gate_contract_hold_safe_queue"} {
		if totals[arm]["evidence_held_mib_ticks"] <= 0 {
			t.Fatalf("contract arm %s evidence-held capacity not positive", arm)
		}
	}
	for _, arm := range []string{"gate", "gate_contract", "gate_hold_safe", "gate_queue", "gate_contract_hold_safe_queue"} {
		if totals[arm]["unsafe_slice_accepts"] <= 0 {
			t.Fatalf("gate arm %s hidden-slice exposure not positive", arm)
		}
		if totals[arm]["unsafe_memory_accepts"] != 0 ||
			totals[arm]["stale_accepts"] != 0 ||
			totals[arm]["future_accepts"] != 0 {
			t.Fatalf("gate arm %s safety invariant failed", arm)
		}
	}
	for arm, metrics := range totals {
		if metrics["oracle_invariant_violations"] != 0 {
			t.Fatalf("arm %s oracle invariant violations = %d", arm, metrics["oracle_invariant_violations"])
		}
		if metrics["started"] <= 0 {
			t.Fatalf("arm %s has no started pods", arm)
		}
		if metrics["deadline_misses"] <= 0 {
			t.Fatalf("arm %s has no deadline misses", arm)
		}
	}
}

func TestRepeatArtifactMatchesFrozen(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("data", "integrated-stress.csv"))
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := os.ReadFile(filepath.Join("data", "integrated-stress-repeat.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(base, repeat) {
		t.Fatal("base and repeat CSV differ byte for byte")
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{"data/integrated-stress.csv", base},
		{"data/integrated-stress-repeat.csv", repeat},
	} {
		sum := sha256.Sum256(file.data)
		if got := hex.EncodeToString(sum[:]); got != frozenCSVSHA256 {
			t.Fatalf("%s SHA-256 = %s, want %s", file.path, got, frozenCSVSHA256)
		}
	}
}

func validateRow(t *testing.T, row rawRow) {
	t.Helper()
	expectedProfiles := map[string]struct {
		sigma, rho, bound, hiddenMax, hiddenStep, margin, maxAge int
		refresh, hold, podGone, unprepare, hiddenSlice           int
	}{
		"moderate": {32, 500, 112, 256, 32, 256, 3000, 2, 2, 1, 2, 1},
		"harsh":    {64, 800, 224, 512, 64, 512, 3000, 3, 3, 2, 4, 2},
	}
	profile, ok := expectedProfiles[row.StressProfile]
	if !ok {
		t.Fatalf("unknown stress profile %q", row.StressProfile)
	}
	if row.Cards != loadCardCount(row.Load) || row.Pods != loadPodCount(row.Load) || row.Ticks != ticks {
		t.Fatalf("load parameters wrong for %s", cellKey(row))
	}
	if row.NoiseSigmaMiB != profile.sigma || row.NoiseBiasMiB != int64(profile.sigma/2) ||
		row.NoiseRhoPermille != profile.rho || row.NoiseBoundMiB != int64(profile.bound) ||
		row.RefreshTicks != profile.refresh || row.HoldBeforeTicks != profile.hold ||
		row.PodGoneEvidenceDelayTicks != profile.podGone ||
		row.UnprepareEvidenceDelayTicks != profile.unprepare ||
		row.HiddenMemoryMaxMiB != int64(profile.hiddenMax) ||
		row.HiddenMemoryStepMiB != int64(profile.hiddenStep) ||
		row.HiddenSliceMax != profile.hiddenSlice {
		t.Fatalf("profile parameters wrong for %s", cellKey(row))
	}
	if row.Arm == "declared_only" {
		if row.MarginMiB != 0 || row.MaxAgeMillis != 0 {
			t.Fatalf("declared_only effective gate values should be 0: %s", cellKey(row))
		}
	} else if row.MarginMiB != int64(profile.margin) || row.MaxAgeMillis != int64(profile.maxAge) {
		t.Fatalf("gate profile parameters wrong for %s", cellKey(row))
	}
	if row.Attempts != row.PlannedBookings+row.PlanningRejects {
		t.Fatalf("attempts identity failed for %s", cellKey(row))
	}
	if row.CapacityHeldMiBticks != row.PrestartHoldMiBticks+row.EvidenceHeldMiBticks {
		t.Fatalf("capacity held identity failed for %s", cellKey(row))
	}
	if row.StaleAccepts != row.MissingAccepts+row.FlaggedAccepts+row.ExpiredAccepts {
		t.Fatalf("stale identity failed for %s", cellKey(row))
	}
	if row.Started > row.PlannedBookings || row.Completed > row.Started ||
		row.DeadlineMisses > row.Pods || row.DeadlineRejections > row.Pods ||
		row.UnsafeMemoryAccepts > row.Started || row.UnsafeSliceAccepts > row.Started ||
		row.StaleAccepts+row.FutureAccepts > row.Started ||
		row.PrematureReleaseViolations > row.Completed ||
		row.DuplicateRebindViolations > row.Started ||
		row.PrestartHoldConflicts > row.PlannedBookings ||
		row.OracleInvariantViolations != 0 {
		t.Fatalf("row bound identity failed for %s", cellKey(row))
	}
	if row.Started == 0 {
		if !math.IsNaN(row.WaitP50Ticks) || !math.IsNaN(row.WaitP95Ticks) {
			t.Fatalf("blank wait cell failed for %s", cellKey(row))
		}
	} else if math.IsNaN(row.WaitP50Ticks) || math.IsNaN(row.WaitP95Ticks) ||
		row.WaitP50Ticks > row.WaitP95Ticks || row.UtilizationPercent < 0 ||
		row.UtilizationPercent > 100 {
		t.Fatalf("wait/utilization bounds failed for %s", cellKey(row))
	}
	if row.Arm == "declared_only" {
		return
	}
	switch row.Arm {
	case "gate", "gate_contract", "gate_hold_safe", "gate_queue", "gate_contract_hold_safe_queue":
		if row.UnsafeMemoryAccepts != 0 || row.StaleAccepts != 0 || row.FutureAccepts != 0 {
			t.Fatalf("gate safety failed for %s", cellKey(row))
		}
	default:
		t.Fatalf("unknown arm %q", row.Arm)
	}
	if row.Arm == "gate_contract" || row.Arm == "gate_contract_hold_safe_queue" {
		if row.PrematureReleaseViolations != 0 || row.DuplicateRebindViolations != 0 {
			t.Fatalf("contract lifecycle failed for %s", cellKey(row))
		}
	}
	if row.Arm == "gate_hold_safe" || row.Arm == "gate_contract_hold_safe_queue" {
		if row.PrestartHoldConflicts != 0 {
			t.Fatalf("hold-safe conflict failed for %s", cellKey(row))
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
		seed, err := strconv.ParseInt(record[2], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, rawRow{
			Load:                        record[0],
			StressProfile:               record[1],
			Seed:                        seed,
			Arm:                         record[3],
			Cards:                       atoi(t, record[4]),
			Pods:                        atoi(t, record[5]),
			Ticks:                       atoi(t, record[6]),
			NoiseSigmaMiB:               atoi(t, record[7]),
			NoiseBiasMiB:                int64(atoi(t, record[8])),
			NoiseRhoPermille:            atoi(t, record[9]),
			NoiseBoundMiB:               int64(atoi(t, record[10])),
			MarginMiB:                   int64(atoi(t, record[11])),
			MaxAgeMillis:                int64(atoi(t, record[12])),
			RefreshTicks:                atoi(t, record[13]),
			HoldBeforeTicks:             atoi(t, record[14]),
			PodGoneEvidenceDelayTicks:   atoi(t, record[15]),
			UnprepareEvidenceDelayTicks: atoi(t, record[16]),
			HiddenMemoryMaxMiB:          int64(atoi(t, record[17])),
			HiddenMemoryStepMiB:         int64(atoi(t, record[18])),
			HiddenSliceMax:              atoi(t, record[19]),
			Attempts:                    atoi(t, record[20]),
			PlannedBookings:             atoi(t, record[21]),
			PlanningRejects:             atoi(t, record[22]),
			Started:                     atoi(t, record[23]),
			Completed:                   atoi(t, record[24]),
			DeadlineMisses:              atoi(t, record[25]),
			DeadlineRejections:          atoi(t, record[26]),
			UnsafeMemoryAccepts:         atoi(t, record[27]),
			UnsafeSliceAccepts:          atoi(t, record[28]),
			StaleAccepts:                atoi(t, record[29]),
			FutureAccepts:               atoi(t, record[30]),
			MissingAccepts:              atoi(t, record[31]),
			FlaggedAccepts:              atoi(t, record[32]),
			ExpiredAccepts:              atoi(t, record[33]),
			MarginBandAccepts:           atoi(t, record[34]),
			PrestartHoldConflicts:       atoi(t, record[35]),
			PrematureReleaseViolations:  atoi(t, record[36]),
			DuplicateRebindViolations:   atoi(t, record[37]),
			ActivationGateRejects:       atoi(t, record[38]),
			BindFailures:                intAt(t, record[39]),
			UnsafeMemoryCardTicks:       atoi(t, record[40]),
			UnsafeSliceCardTicks:        atoi(t, record[41]),
			WaitingPodTicks:             int64(atoi(t, record[42])),
			WaitP50Ticks:                optionalFloat(t, record[43]),
			WaitP95Ticks:                optionalFloat(t, record[44]),
			UtilizationPercent:          requiredFloat(t, record[45]),
			IdleGapMiBticks:             int64(atoi(t, record[46])),
			PrestartHoldMiBticks:        int64(atoi(t, record[47])),
			EvidenceHeldMiBticks:        int64(atoi(t, record[48])),
			CapacityHeldMiBticks:        int64(atoi(t, record[49])),
			OracleInvariantViolations:   atoi(t, record[50]),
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

func intAt(t *testing.T, value string) int {
	t.Helper()
	return atoi(t, value)
}

func requiredFloat(t *testing.T, value string) float64 {
	t.Helper()
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		t.Fatalf("float %q: %v", value, err)
	}
	return parsed
}

func optionalFloat(t *testing.T, value string) float64 {
	t.Helper()
	if value == "" {
		return math.NaN()
	}
	return requiredFloat(t, value)
}

func cellKey(row rawRow) string {
	return row.Load + "/" + row.StressProfile + "/" + strconv.FormatInt(row.Seed, 10) + "/" + row.Arm
}

func gridKey(row rawRow) string {
	return cellKey(row)
}

func expectedGridOrder() []string {
	loads := []string{"light", "medium", "tight"}
	profiles := []string{"moderate", "harsh"}
	arms := []string{
		"declared_only", "gate", "gate_contract", "gate_hold_safe", "gate_queue",
		"gate_contract_hold_safe_queue",
	}
	order := make([]string, 0, 720)
	for _, load := range loads {
		for _, profile := range profiles {
			for seed := int64(1); seed <= 20; seed++ {
				for _, arm := range arms {
					order = append(order, load+"/"+profile+"/"+strconv.FormatInt(seed, 10)+"/"+arm)
				}
			}
		}
	}
	return order
}

func loadProfileName(load string) string {
	switch load {
	case "light", "medium", "tight":
		return load
	default:
		return ""
	}
}

func loadCardCount(load string) int {
	switch load {
	case "light":
		return 9
	case "medium":
		return 6
	case "tight":
		return 4
	default:
		return 0
	}
}

func loadPodCount(load string) int {
	switch load {
	case "light":
		return 90
	case "medium":
		return 120
	case "tight":
		return 160
	default:
		return 0
	}
}

func sumTight(rows []rawRow, arm string, value func(rawRow) int) int {
	total := 0
	for _, row := range rows {
		if row.Load == "tight" && row.Arm == arm {
			total += value(row)
		}
	}
	return total
}

func rowValue(t *testing.T, row rawRow, column string) int {
	t.Helper()
	switch column {
	case "attempts":
		return row.Attempts
	case "planned_bookings":
		return row.PlannedBookings
	case "planning_rejects":
		return row.PlanningRejects
	case "started":
		return row.Started
	case "completed":
		return row.Completed
	case "deadline_misses":
		return row.DeadlineMisses
	case "deadline_rejections":
		return row.DeadlineRejections
	case "unsafe_memory_accepts":
		return row.UnsafeMemoryAccepts
	case "unsafe_slice_accepts":
		return row.UnsafeSliceAccepts
	case "stale_accepts":
		return row.StaleAccepts
	case "future_accepts":
		return row.FutureAccepts
	case "prestart_hold_conflicts":
		return row.PrestartHoldConflicts
	case "premature_release_violations":
		return row.PrematureReleaseViolations
	case "duplicate_rebind_violations":
		return row.DuplicateRebindViolations
	case "evidence_held_mib_ticks":
		return int(row.EvidenceHeldMiBticks)
	case "capacity_held_mib_ticks":
		return int(row.CapacityHeldMiBticks)
	case "oracle_invariant_violations":
		return row.OracleInvariantViolations
	default:
		t.Fatalf("unknown column %q", column)
		return 0
	}
}
