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
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
)

const csvSHA256 = "bbbbe530c40c4bc95b4347e56fe8c5af80d1b900141b3574f9d0167b9c7b5c7e"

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

func sha256Bytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256Bytes(data)
}

func checkHeader(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("header = %v, want %v", got, want)
	}
}

func cellKeyOf(record []string) string {
	return strings.Join(record[:5], "/")
}

func TestFrozenArtifactsAndCells(t *testing.T) {
	primaryPath := "data/hold-safe.csv"
	repeatPath := "data/hold-safe-repeat.csv"
	if got := sha256File(t, primaryPath); got != csvSHA256 {
		t.Fatalf("primary CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	if got := sha256File(t, repeatPath); got != csvSHA256 {
		t.Fatalf("repeat CSV SHA-256 = %s; want %s", got, csvSHA256)
	}

	primary := readCSV(t, primaryPath)
	if len(primary) != 271 {
		t.Fatalf("CSV rows = %d, want 271 including header", len(primary))
	}
	checkHeader(t, primary[0], cellHeader)
	index := make(map[string]int, len(cellHeader))
	for position, name := range cellHeader {
		index[name] = position
	}

	expectedOrder := make([]string, 0, 270)
	for _, arm := range arms {
		for _, backfill := range backfillArms {
			for _, holdBefore := range holdBeforeLevelsMillis {
				for _, duration := range durationLevelsMillis {
					for _, load := range loadLevels {
						expectedOrder = append(expectedOrder,
							strings.Join([]string{
								arm.name, backfill.name,
								strconv.FormatInt(holdBefore, 10),
								strconv.FormatInt(duration, 10),
								strconv.Itoa(load),
							}, "/"))
					}
				}
			}
		}
	}
	if len(expectedOrder) != 270 {
		t.Fatalf("expected order length = %d, want 270", len(expectedOrder))
	}

	seen := make(map[string]bool, 270)
	holdSafeCostPass := map[string]int{}
	holdSafeCostFail := map[string]int{}
	for rowIndex, record := range primary[1:] {
		if len(record) != len(cellHeader) {
			t.Fatalf("row %d has %d columns, want %d", rowIndex+1, len(record), len(cellHeader))
		}
		key := cellKeyOf(record)
		if key != expectedOrder[rowIndex] {
			t.Fatalf("row %d key = %s, want %s", rowIndex+1, key, expectedOrder[rowIndex])
		}
		if seen[key] {
			t.Fatalf("duplicate cell %s", key)
		}
		seen[key] = true
		if record[index["seeds"]] != "20" {
			t.Fatalf("cell %s seeds = %s, want 20", key, record[index["seeds"]])
		}
		if record[index["consistency_violations"]] != "0" {
			t.Fatalf("cell %s consistency_violations = %s", key, record[index["consistency_violations"]])
		}
		if record[index["active_no_hard_end_violations"]] != "0" {
			t.Fatalf("cell %s active_no_hard_end_violations = %s", key, record[index["active_no_hard_end_violations"]])
		}
		arm, known := armByName(record[index["arm"]])
		if !known {
			t.Fatalf("cell %s has unknown arm", key)
		}
		if arm.holdSafe {
			if record[index["hold_conflict_count"]] != "0" ||
				record[index["acquisition_conflict_count"]] != "0" ||
				record[index["overlap_violations"]] != "0" ||
				record[index["hold_verdict"]] != "pass" ||
				record[index["invariant_verdict"]] != "pass" {
				t.Fatalf("hold-safe cell %s has violations: %v", key, record)
			}
			if record[index["cost_verdict"]] == "pass" {
				holdSafeCostPass[arm.name]++
			} else if record[index["cost_verdict"]] == "fail" {
				holdSafeCostFail[arm.name]++
			} else {
				t.Fatalf("hold-safe cell %s cost_verdict = %s", key, record[index["cost_verdict"]])
			}
		}
		if arm.name == "current" && record[index["hold_conflict_count"]] == "0" {
			t.Fatalf("current cell %s unexpectedly has zero hold conflicts", key)
		}
		if arm.replan && arm.carry {
			if record[index["duplicate_replan_conflicts"]] != "0" ||
				record[index["phantom_replan_conflicts"]] != "0" ||
				record[index["replan_conflict_count"]] != "0" ||
				record[index["replan_verdict"]] != "pass" {
				t.Fatalf("carry cell %s has replan conflicts: %v", key, record)
			}
		}
		if arm.name == "current_replan_nocarry" {
			if record[index["duplicate_replan_conflicts"]] == "0" ||
				record[index["overlap_violations"]] == "0" ||
				record[index["replan_verdict"]] != "fail" {
				t.Fatalf("no-carry cell %s missing conflicts: %v", key, record)
			}
		}
	}
	if len(seen) != 270 {
		t.Fatalf("unique cells = %d, want 270", len(seen))
	}
	if holdSafeCostPass["hold_safe"] != 1 || holdSafeCostFail["hold_safe"] != 53 {
		t.Fatalf("hold_safe cost pass/fail = %d/%d, want 1/53",
			holdSafeCostPass["hold_safe"], holdSafeCostFail["hold_safe"])
	}
	if holdSafeCostPass["hold_safe_replan_carry"] != 0 || holdSafeCostFail["hold_safe_replan_carry"] != 54 {
		t.Fatalf("hold_safe_replan_carry cost pass/fail = %d/%d, want 0/54",
			holdSafeCostPass["hold_safe_replan_carry"], holdSafeCostFail["hold_safe_replan_carry"])
	}

	byKey := make(map[string][]string, 270)
	for _, record := range primary[1:] {
		byKey[cellKeyOf(record)] = record
	}
	wantCells := map[string][]string{
		"current/on/60000/60000/4": {
			"current", "on", "60000", "60000", "4", "20", "4.000", "0.000", "0.000", "4.000",
			"44250.000", "302250.000", "11250.000", "0.750", "33.677", "1.744",
			"51", "20", "37", "0", "0", "0", "0", "0", "0", "0",
			"0/20/0", "0.000", "0.000", "0.000", "0.000", "-", "-", "-", "pass",
		},
		"hold_safe/on/60000/60000/4": {
			"hold_safe", "on", "60000", "60000", "4", "20", "4.000", "0.000", "0.000", "4.000",
			"85875.000", "302250.000", "14250.000", "0.950", "33.677", "1.744",
			"0", "0", "0", "0", "0", "0", "0", "0", "0", "0",
			"0/2/18", "41625.000", "0.000", "0.000", "-3000.000", "pass", "pass", "-", "pass",
		},
		"hold_safe/on/300000/60000/4": {
			"hold_safe", "on", "300000", "60000", "4", "20", "4.000", "0.000", "0.000", "4.000",
			"351375.000", "302250.000", "9000.000", "0.600", "33.677", "1.744",
			"0", "0", "0", "0", "0", "0", "0", "0", "0", "0",
			"0/0/20", "302625.000", "0.000", "0.000", "750.000", "fail", "pass", "-", "pass",
		},
		"hold_safe/on/600000/600000/12": {
			"hold_safe", "on", "600000", "600000", "12", "20", "3.000", "9.000", "6.000", "3.000",
			"400000.000", "600000.000", "0.000", "0.000", "42.292", "14.506",
			"0", "0", "0", "0", "0", "0", "0", "0", "0", "0",
			"17/0/3", "-97250.000", "0.000", "3.000", "0.000", "fail", "pass", "-", "pass",
		},
		"current_replan_carry/on/60000/60000/4": {
			"current_replan_carry", "on", "60000", "60000", "4", "20", "4.000", "0.000", "0.000", "4.000",
			"44250.000", "302250.000", "11250.000", "0.750", "33.677", "1.744",
			"51", "20", "44", "0", "0", "0", "0", "0", "0", "0",
			"0/20/0", "0.000", "0.000", "0.000", "0.000", "pass", "-", "pass", "pass",
		},
		"hold_safe_replan_carry/on/60000/60000/4": {
			"hold_safe_replan_carry", "on", "60000", "60000", "4", "20", "4.000", "0.000", "0.000", "4.000",
			"105750.000", "302250.000", "9750.000", "0.650", "33.677", "1.744",
			"0", "0", "0", "0", "0", "0", "0", "0", "0", "0",
			"0/2/18", "61500.000", "0.000", "0.000", "1500.000", "fail", "pass", "pass", "pass",
		},
		"current_replan_nocarry/on/60000/60000/12": {
			"current_replan_nocarry", "on", "60000", "60000", "12", "20", "12.000", "0.000", "0.000", "12.000",
			"89875.000", "322750.000", "12000.000", "2.400", "36.271", "5.586",
			"171", "20", "78", "76", "38", "0", "38", "0", "0", "0",
			"19/1/0", "-8875.000", "0.000", "0.000", "24250.000", "pass", "-", "fail", "fail",
		},
	}
	for key, want := range wantCells {
		got, ok := byKey[key]
		if !ok {
			t.Fatalf("missing key cell %s", key)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("cell %s = %v, want %v", key, got, want)
		}
	}
}

func TestRunnerHypothesesAndRepeatMatchRecordedArtifacts(t *testing.T) {
	fixed, err := buildScenario()
	if err != nil {
		t.Fatal(err)
	}
	runs := runGrid(fixed)
	if len(runs) != 5_400 {
		t.Fatalf("runs = %d, want 5400", len(runs))
	}
	for _, run := range runs {
		if run.placed < 1 {
			t.Fatalf("run has no placed booking: %+v", run)
		}
		if run.consistencyViolations != 0 {
			t.Fatalf("run has consistency violations: %+v", run)
		}
	}
	cells := summarizeGrid(runs)
	if len(cells) != 270 {
		t.Fatalf("cells = %d, want 270", len(cells))
	}

	summary := evaluateHypotheses(cells)
	if !summary.H1Supported {
		t.Fatalf("H1 should be supported: %+v", summary)
	}
	if summary.H1CurrentCells != 54 || summary.H1CurrentHoldConflicts != 6522 ||
		summary.H1CurrentPositiveCells != 54 || summary.H1CurrentPositiveRuns != 1080 {
		t.Fatalf("H1 stats = %+v", summary)
	}
	if !summary.H2Supported {
		t.Fatalf("H2 should be supported: %+v", summary)
	}
	if summary.H2HoldSafeCells != 108 ||
		summary.H2HoldSafeHoldConflicts != 0 ||
		summary.H2HoldSafeAcquisitionConflicts != 0 ||
		summary.H2HoldSafeOverlapViolations != 0 ||
		summary.H2HoldSafeConsistencyFailures != 0 ||
		summary.H2HoldSafeActiveViolations(cells) != 0 {
		t.Fatalf("H2 stats = %+v", summary)
	}
	if !summary.H3Supported {
		t.Fatalf("H3 should be supported: %+v", summary)
	}
	if summary.H3CarryCells != 108 ||
		summary.H3CarryDuplicateConflicts != 0 ||
		summary.H3CarryPhantomConflicts != 0 ||
		summary.H3NoCarryDuplicateConflicts != 2322 ||
		summary.H3NoCarryOverlapViolations != 3846 ||
		summary.H3NoCarryReplanRejections != 630 {
		t.Fatalf("H3 stats = %+v", summary)
	}
	if summary.H4Supported {
		t.Fatalf("H4 should be unsupported under the frozen tolerance: %+v", summary)
	}
	if summary.H4HoldSafeCells != 108 || summary.H4HoldSafeCostPassCells != 1 {
		t.Fatalf("H4 stats = %+v", summary)
	}

	tempDir := t.TempDir()
	tempPath := filepath.Join(tempDir, "hold-safe-temp.csv")
	if err := writeCellCSV(tempPath, cells); err != nil {
		t.Fatal(err)
	}
	tempBytes, err := os.ReadFile(tempPath)
	if err != nil {
		t.Fatal(err)
	}
	primaryBytes, err := os.ReadFile("data/hold-safe.csv")
	if err != nil {
		t.Fatal(err)
	}
	repeatBytes, err := os.ReadFile("data/hold-safe-repeat.csv")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(primaryBytes, repeatBytes) {
		t.Fatal("primary and repeat CSV bytes differ")
	}
	if !bytes.Equal(tempBytes, primaryBytes) {
		t.Fatal("regenerated CSV bytes differ from recorded primary CSV")
	}
	if got := sha256Bytes(tempBytes); got != csvSHA256 {
		t.Fatalf("regenerated CSV SHA-256 = %s, want %s", got, csvSHA256)
	}
}

func syntheticBooking(
	requestID, cardID, node, poolID, deviceID string,
	startMillis, endMillis, holdStartMillis int64,
	slices int, memoryMiB int64,
) reservation.Booking {
	return reservation.Booking{
		RequestID: requestID,
		Pod: model.Pod{
			ID: "ns/" + requestID, Slices: slices, MemoryMiB: memoryMiB,
			DurationMillis: endMillis - startMillis,
		},
		Placement:       model.Placement{Node: node, CardID: cardID},
		PoolID:          poolID,
		DeviceID:        deviceID,
		StartMillis:     startMillis,
		EndMillis:       endMillis,
		HoldStartMillis: holdStartMillis,
		Score:           1,
	}
}

func TestIndependentCheckerNonVacuous(t *testing.T) {
	fixed, err := buildScenario()
	if err != nil {
		t.Fatal(err)
	}
	const card3 = "zone-b/card-1"
	const node3 = "zone-b"
	const pool3 = "zone-b"
	const device3 = "gpu-b1"
	const card0 = "zone-a/card-0"
	const node0 = "zone-a"
	const pool0 = "zone-a"
	const device0 = "gpu-a0"
	horizonEnd := nowMillis + horizonMillis

	t.Run("earlier booking hold interval", func(t *testing.T) {
		first := syntheticBooking("b1", card3, node3, pool3, device3, nowMillis+100_000, nowMillis+400_000, nowMillis, 2, 4096)
		second := syntheticBooking("b2", card3, node3, pool3, device3, nowMillis+400_000, nowMillis+500_000, nowMillis+370_000, 2, 4096)
		hold, acquisition := checkHoldConflicts(fixed, []reservation.Booking{first, second}, nil, nil, nowMillis, horizonEnd, gateMarginMiB)
		if hold != 1 || acquisition != 0 {
			t.Fatalf("hold/acquisition = %d/%d, want 1/0", hold, acquisition)
		}
	})

	t.Run("prior commitment and live lease acquisition conflicts", func(t *testing.T) {
		booking := syntheticBooking("b1", card3, node3, pool3, device3, nowMillis+500_000, nowMillis+560_000, nowMillis+470_000, 2, 4096)
		commitments := []reservation.Commitment{{
			ID: "prior", CardID: card3, DeviceID: "zone-b/gpu-b1",
			StartMillis: nowMillis + 450_000, EndMillis: nowMillis + 480_000,
			Slices: 1, MemoryMiB: 1024,
		}}
		hold, acquisition := checkHoldConflicts(fixed, []reservation.Booking{booking}, nil, commitments, nowMillis, horizonEnd, gateMarginMiB)
		if hold != 1 || acquisition != 1 {
			t.Fatalf("commitment hold/acquisition = %d/%d, want 1/1", hold, acquisition)
		}
		lease := model.Lease{
			ID: "prior-lease", Placement: model.Placement{Node: node3, CardID: card3},
			State: model.LeasePending, StartMillis: nowMillis, ScheduledEndMillis: nowMillis + 680_000,
			DeviceID: "zone-b/gpu-b1", Slices: 2, MemoryMiB: 4096,
		}
		booking2 := syntheticBooking("b2", card3, node3, pool3, device3, nowMillis+700_000, nowMillis+760_000, nowMillis+670_000, 2, 4096)
		hold, acquisition = checkHoldConflicts(fixed, []reservation.Booking{booking2}, []model.Lease{lease}, nil, nowMillis, horizonEnd, gateMarginMiB)
		if hold != 1 || acquisition != 1 {
			t.Fatalf("lease hold/acquisition = %d/%d, want 1/1", hold, acquisition)
		}
	})

	t.Run("execution overlap and active unbounded lease", func(t *testing.T) {
		first := syntheticBooking("o1", card3, node3, pool3, device3, nowMillis+100_000, nowMillis+200_000, nowMillis+100_000, 2, 4096)
		second := syntheticBooking("o2", card3, node3, pool3, device3, nowMillis+100_000, nowMillis+200_000, nowMillis+100_000, 2, 4096)
		overlap, active := checkOccupancyAndOverlap(fixed, []reservation.Booking{first, second}, nowMillis, horizonEnd, gateMarginMiB)
		if overlap != 2 || active != 0 {
			t.Fatalf("overlap/active = %d/%d, want 2/0", overlap, active)
		}
		blocked := syntheticBooking("blocked", card0, node0, pool0, device0, nowMillis, nowMillis+60_000, nowMillis, 4, 8192)
		overlap, active = checkOccupancyAndOverlap(fixed, []reservation.Booking{blocked}, nowMillis, horizonEnd, gateMarginMiB)
		if overlap == 0 || active == 0 {
			t.Fatalf("active-unbounded overlap/active = %d/%d, want positive", overlap, active)
		}
	})

	t.Run("replan duplicate and phantom conflicts", func(t *testing.T) {
		held := syntheticBooking("reqH", card3, node3, pool3, device3, nowMillis+100_000, nowMillis+400_000, nowMillis+70_000, 2, 4096)
		replanned := syntheticBooking("reqR", card3, node3, pool3, device3, nowMillis+150_000, nowMillis+300_000, nowMillis+120_000, 2, 4096)
		noCarry, _ := armByName("current_replan_nocarry")
		duplicate, phantom := checkReplanConflicts(fixed, noCarry, []reservation.Booking{held}, []reservation.Booking{replanned}, reservation.Options{}, nil, gateMarginMiB)
		if duplicate != 1 || phantom != 0 {
			t.Fatalf("no-carry duplicate/phantom = %d/%d, want 1/0", duplicate, phantom)
		}
		carry, _ := armByName("current_replan_carry")
		doubleCarry := reservation.Options{
			Leases: []model.Lease{{ID: "held-lease-reqH"}},
			Commitments: []reservation.Commitment{{
				ID: "held:reqH", CardID: card3, DeviceID: "zone-b/gpu-b1",
				StartMillis: held.HoldStartMillis, EndMillis: held.EndMillis, Slices: 2, MemoryMiB: 4096,
			}},
		}
		duplicate, phantom = checkReplanConflicts(fixed, carry, []reservation.Booking{held}, nil, doubleCarry, nil, gateMarginMiB)
		if duplicate != 0 || phantom != 1 {
			t.Fatalf("double-carry duplicate/phantom = %d/%d, want 0/1", duplicate, phantom)
		}
		pendingHeld := reservation.Options{Leases: []model.Lease{{ID: "held-lease-reqH"}}}
		_, phantom = checkReplanConflicts(fixed, carry, []reservation.Booking{held}, nil, pendingHeld, []reservation.Request{{ID: "reqH"}}, gateMarginMiB)
		if phantom != 1 {
			t.Fatalf("pending-held phantom = %d, want 1", phantom)
		}
	})

	t.Run("real planner legacy versus hold-safe", func(t *testing.T) {
		currentArm, _ := armByName("current")
		options := planOptions(currentArm, backfillArms[0], 30_000, fixed)
		options.Inventory = []model.Card{fixed.cards[3]}
		options.Leases = []model.Lease{fixed.leases[2]}
		options.Commitments = nil
		options.Devices = fixed.devices[3:4]
		request := reservation.Request{
			ID: "req-test",
			Pod: model.Pod{
				ID: "ns/req-test", Slices: 2, MemoryMiB: 4096, DurationMillis: 60_000,
			},
			EarliestStartMillis: nowMillis,
			DurationMillis:      60_000,
		}
		legacy, legacyErrs := reservation.Plan([]reservation.Request{request}, options)
		if len(legacy) != 1 || len(legacyErrs) != 0 {
			t.Fatalf("legacy bookings=%+v errs=%v", legacy, legacyErrs)
		}
		if legacy[0].StartMillis != nowMillis+210_000 || legacy[0].HoldStartMillis != nowMillis+180_000 {
			t.Fatalf("legacy booking = %+v, want start at hard end with overlapping hold", legacy[0])
		}
		mini := scenario{cards: []model.Card{fixed.cards[3]}}
		hold, acquisition := checkHoldConflicts(mini, legacy, options.Leases, nil, nowMillis, horizonEnd, gateMarginMiB)
		if hold != 1 || acquisition != 1 {
			t.Fatalf("legacy hold/acquisition = %d/%d, want 1/1", hold, acquisition)
		}
		safeOptions := options
		safeOptions.RespectHoldIntervals = true
		safe, safeErrs := reservation.Plan([]reservation.Request{request}, safeOptions)
		if len(safe) != 1 || len(safeErrs) != 0 {
			t.Fatalf("hold-safe bookings=%+v errs=%v", safe, safeErrs)
		}
		if safe[0].StartMillis != nowMillis+240_000 || safe[0].HoldStartMillis != nowMillis+210_000 {
			t.Fatalf("hold-safe booking = %+v, want start after hard end plus hold", safe[0])
		}
		hold, acquisition = checkHoldConflicts(mini, safe, safeOptions.Leases, nil, nowMillis, horizonEnd, gateMarginMiB)
		if hold != 0 || acquisition != 0 {
			t.Fatalf("hold-safe hold/acquisition = %d/%d, want 0/0", hold, acquisition)
		}
	})
}

func TestRequestSetsAreDeterministicAndStructured(t *testing.T) {
	first := buildRequests(7, 300_000)
	second := buildRequests(7, 300_000)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("request set is not deterministic for one seed")
	}
	if len(first) != requestsPerSeed {
		t.Fatalf("request count = %d, want %d", len(first), requestsPerSeed)
	}
	for index, request := range first {
		if request.ID != "req"+pad2(index) || request.DurationMillis != 300_000 {
			t.Fatalf("request %d = %+v", index, request)
		}
		if request.Pod.Slices < 1 || request.Pod.Slices > 2 {
			t.Fatalf("request %d slices = %d", index, request.Pod.Slices)
		}
		if index%4 == 0 {
			if request.Pod.Priority != 10 || request.EarliestStartMillis != nowMillis+600_000 || request.Pod.DeadlineMillis != 0 {
				t.Fatalf("anchor request %d = %+v", index, request)
			}
		} else {
			if request.Pod.Priority != 0 || request.EarliestStartMillis < nowMillis {
				t.Fatalf("non-anchor request %d = %+v", index, request)
			}
			if index%2 == 1 && request.Pod.DeadlineMillis != nowMillis+1_200_000 {
				t.Fatalf("deadline request %d = %+v", index, request)
			}
		}
		if index%5 == 2 && request.TopologyConstraint.Node != "zone-b" {
			t.Fatalf("topology request %d = %+v", index, request)
		}
	}
}

func pad2(value int) string {
	if value < 10 {
		return "0" + strconv.Itoa(value)
	}
	return strconv.Itoa(value)
}
