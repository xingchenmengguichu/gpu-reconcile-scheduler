package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

const (
	summarySHA256 = "b2d8301ec63add7ca6ecef5c4b68e5e36b6b85d30c1bbf0184ffaf1d9c115286"
	runsSHA256    = "1307e1b89632544b32596053be3ab88cdf1d90c88138fb3458b282d41c7fe13f"
	reclaimSHA256 = "ccfdba2ff0e1b28c5cebff9ecee4b977f11f9d716b70bade44cd156d97165c21"
)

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

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func checkHeader(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("header = %v, want %v", got, want)
	}
}

func TestFrozenArtifactsAndCells(t *testing.T) {
	summaryPath := "data/reservation-ablation.csv"
	runsPath := "data/reservation-ablation-runs.csv"
	reclaimPath := "data/reservation-ablation-reclaim.csv"
	if got := sha256File(t, summaryPath); got != summarySHA256 {
		t.Fatalf("summary CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	if got := sha256File(t, runsPath); got != runsSHA256 {
		t.Fatalf("runs CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	if got := sha256File(t, reclaimPath); got != reclaimSHA256 {
		t.Fatalf("reclaim CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}

	summary := readCSV(t, summaryPath)
	if len(summary) != 55 {
		t.Fatalf("summary rows = %d, want 55 including header", len(summary))
	}
	checkHeader(t, summary[0], cellHeader)
	runs := readCSV(t, runsPath)
	if len(runs) != 1081 {
		t.Fatalf("run rows = %d, want 1081 including header", len(runs))
	}
	checkHeader(t, runs[0], runHeader)
	reclaim := readCSV(t, reclaimPath)
	if len(reclaim) != 10 {
		t.Fatalf("reclaim rows = %d, want 10 including header", len(reclaim))
	}
	checkHeader(t, reclaim[0], reclaimHeader)

	type cellKey struct {
		backfill     string
		holdBefore   string
		duration     string
		loadRequests string
	}
	cellByKey := make(map[cellKey][]string, 54)
	for _, row := range summary[1:] {
		if len(row) != len(cellHeader) {
			t.Fatalf("summary row has %d columns: %v", len(row), row)
		}
		key := cellKey{row[0], row[1], row[2], row[3]}
		if _, exists := cellByKey[key]; exists {
			t.Fatalf("duplicate cell %+v", key)
		}
		cellByKey[key] = row
		if row[4] != "20" {
			t.Fatalf("cell %+v seeds = %s, want 20", key, row[4])
		}
		if row[14] != "0" || row[15] != "0" || row[16] != "0" {
			t.Fatalf("cell %+v has nonzero violations: %v", key, row[14:17])
		}
		if row[19] != "pass" {
			t.Fatalf("cell %+v invariant_verdict = %s, want pass", key, row[19])
		}
		if row[0] == "on" {
			if row[18] != "pass" {
				t.Fatalf("cell %+v h1_wait_verdict = %s, want pass", key, row[18])
			}
			if row[17] == "-" {
				t.Fatalf("cell %+v missing paired direction", key)
			}
		} else {
			if row[17] != "-" || row[18] != "-" {
				t.Fatalf("off cell %+v verdict columns = %q/%q, want -/-", key, row[17], row[18])
			}
			if row[11] != "0.000" {
				t.Fatalf("off cell %+v backfill_used_mean = %s, want 0.000", key, row[11])
			}
		}
	}
	if len(cellByKey) != 54 {
		t.Fatalf("unique cells = %d, want 54", len(cellByKey))
	}
	for _, arm := range []string{"on", "off"} {
		for _, hold := range []string{"60000", "300000", "600000"} {
			for _, duration := range []string{"60000", "300000", "600000"} {
				for _, load := range []string{"4", "8", "12"} {
					if _, ok := cellByKey[cellKey{arm, hold, duration, load}]; !ok {
						t.Fatalf("missing cell %+v", cellKey{arm, hold, duration, load})
					}
				}
			}
		}
	}

	seedSeen := make(map[string]map[string]bool)
	for _, row := range runs[1:] {
		if len(row) != len(runHeader) {
			t.Fatalf("run row has %d columns: %v", len(row), row)
		}
		key := row[0] + "/" + row[1] + "/" + row[2] + "/" + row[3]
		if seedSeen[key] == nil {
			seedSeen[key] = make(map[string]bool)
		}
		if seedSeen[key][row[4]] {
			t.Fatalf("duplicate run seed %s in %s", row[4], key)
		}
		seedSeen[key][row[4]] = true
		requests, err := strconv.Atoi(row[5])
		if err != nil {
			t.Fatal(err)
		}
		placed, err := strconv.Atoi(row[6])
		if err != nil {
			t.Fatal(err)
		}
		rejected, err := strconv.Atoi(row[7])
		if err != nil {
			t.Fatal(err)
		}
		if requests != atoiCell(t, row[3]) {
			t.Fatalf("run %s requests = %d, want load %s", key, requests, row[3])
		}
		if placed < 1 || placed+rejected != requests {
			t.Fatalf("run %s placed/rejected = %d/%d, requests %d", key, placed, rejected, requests)
		}
		if row[0] == "off" && row[12] != "0" {
			t.Fatalf("off run %s backfill_used_count = %s, want 0", key, row[12])
		}
		if row[15] != "0" || row[16] != "0" || row[17] != "0" {
			t.Fatalf("run %s has nonzero violations: %v", key, row[15:18])
		}
	}
	if len(seedSeen) != 54 {
		t.Fatalf("run cells = %d, want 54", len(seedSeen))
	}
	for key, seedsSeen := range seedSeen {
		if len(seedsSeen) != 20 {
			t.Fatalf("run cell %s has %d seeds, want 20", key, len(seedsSeen))
		}
		for seed := 1; seed <= 20; seed++ {
			if !seedsSeen[strconv.Itoa(seed)] {
				t.Fatalf("run cell %s missing seed %d", key, seed)
			}
		}
	}

	wantCells := map[cellKey][]string{
		{"on", "60000", "60000", "4"}: {
			"on", "60000", "60000", "4", "20", "4.000", "0.000", "0.000",
			"16500.000", "310500.000", "16500.000", "1.100", "38.047", "2.819",
			"0", "0", "0", "17/3/0", "pass", "pass",
		},
		{"off", "60000", "60000", "4"}: {
			"off", "60000", "60000", "4", "20", "4.000", "0.000", "0.000",
			"72750.000", "310500.000", "0.000", "0.000", "38.047", "2.819",
			"0", "0", "0", "-", "-", "pass",
		},
		{"on", "60000", "300000", "4"}: {
			"on", "60000", "300000", "4", "20", "4.000", "0.000", "0.000",
			"132000.000", "310500.000", "0.000", "0.000", "45.234", "14.093",
			"0", "0", "0", "0/20/0", "pass", "pass",
		},
		{"on", "60000", "300000", "12"}: {
			"on", "60000", "300000", "12", "20", "6.950", "5.050", "5.050",
			"315214.286", "351428.571", "43214.286", "1.000", "51.875", "24.510",
			"0", "0", "0", "19/0/1", "pass", "pass",
		},
		{"on", "60000", "600000", "8"}: {
			"on", "60000", "600000", "8", "20", "3.000", "5.000", "3.000",
			"52000.000", "410000.000", "0.000", "0.000", "49.531", "20.833",
			"0", "0", "0", "0/20/0", "pass", "pass",
		},
		{"on", "300000", "300000", "12"}: {
			"on", "300000", "300000", "12", "20", "6.000", "6.000", "6.000",
			"345000.000", "405000.000", "0.000", "0.000", "49.766", "21.201",
			"0", "0", "0", "0/20/0", "pass", "pass",
		},
		{"on", "600000", "60000", "12"}: {
			"on", "600000", "60000", "12", "20", "12.000", "0.000", "0.000",
			"377750.000", "312250.000", "0.000", "0.000", "41.703", "8.554",
			"0", "0", "0", "0/20/0", "pass", "pass",
		},
		{"off", "600000", "60000", "12"}: {
			"off", "600000", "60000", "12", "20", "12.000", "0.000", "0.000",
			"377750.000", "312250.000", "0.000", "0.000", "41.703", "8.554",
			"0", "0", "0", "-", "-", "pass",
		},
	}
	for key, want := range wantCells {
		got, ok := cellByKey[key]
		if !ok {
			t.Fatalf("missing pinned cell %+v", key)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("cell %+v = %v, want %v", key, got, want)
		}
	}
}

func atoiCell(t *testing.T, raw string) int {
	t.Helper()
	value, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("integer %q: %v", raw, err)
	}
	return value
}

func parseCellFloat(t *testing.T, row []string, index int) float64 {
	t.Helper()
	value, err := strconv.ParseFloat(row[index], 64)
	if err != nil {
		t.Fatalf("float %q: %v", row[index], err)
	}
	return value
}

func TestHypothesesAndVerdicts(t *testing.T) {
	summary := readCSV(t, "data/reservation-ablation.csv")
	runs := readCSV(t, "data/reservation-ablation-runs.csv")
	type pairKey struct{ hold, duration, load string }
	pairs := make(map[pairKey]map[string][]string)
	for _, row := range summary[1:] {
		key := pairKey{row[1], row[2], row[3]}
		if pairs[key] == nil {
			pairs[key] = make(map[string][]string)
		}
		pairs[key][row[0]] = row
	}
	// H1: every paired cell non-worse for backfill on, at least one strict.
	h1NonWorse := true
	h1Strict := false
	for _, pair := range pairs {
		onWait := parseCellFloat(t, pair["on"], 8)
		offWait := parseCellFloat(t, pair["off"], 8)
		if onWait > offWait+1e-9 {
			h1NonWorse = false
		}
		if onWait < offWait-1e-9 {
			h1Strict = true
		}
	}
	if !h1NonWorse || !h1Strict {
		t.Fatalf("H1 failed: nonWorse=%v strict=%v", h1NonWorse, h1Strict)
	}
	// Pin the total paired direction across seeds, including the one worse seed.
	pairedBetter, pairedTies, pairedWorse := 0, 0, 0
	for _, row := range summary[1:] {
		if row[0] != "on" {
			continue
		}
		parts := strings.Split(row[17], "/")
		if len(parts) != 3 {
			t.Fatalf("bad paired direction %q", row[17])
		}
		better, ties, worse := atoiCell(t, parts[0]), atoiCell(t, parts[1]), atoiCell(t, parts[2])
		if better+ties+worse != 20 {
			t.Fatalf("paired direction %q does not sum to 20", row[17])
		}
		pairedBetter += better
		pairedTies += ties
		pairedWorse += worse
	}
	if pairedBetter != 149 || pairedTies != 390 || pairedWorse != 1 {
		t.Fatalf("paired totals = %d/%d/%d, want 149/390/1", pairedBetter, pairedTies, pairedWorse)
	}
	if got := pairs[pairKey{"60000", "300000", "12"}]["on"][17]; got != "19/0/1" {
		t.Fatalf("negative-direction cell paired = %s, want 19/0/1", got)
	}

	// H2: off never uses idle gaps; on uses them in at least one cell.
	h2OffZero := true
	for _, row := range runs[1:] {
		if row[0] == "off" && row[12] != "0" {
			h2OffZero = false
		}
	}
	h2OnUsed := false
	onBackfillCells := 0
	for _, row := range summary[1:] {
		if row[0] != "on" {
			continue
		}
		if parseCellFloat(t, row, 11) > 0 {
			h2OnUsed = true
			onBackfillCells++
		}
	}
	if !h2OffZero || !h2OnUsed || onBackfillCells != 8 {
		t.Fatalf("H2 failed: offZero=%v onUsed=%v onCells=%d", h2OffZero, h2OnUsed, onBackfillCells)
	}

	// H3: hold-before cost across the nine duration/load pairs.
	h3WaitNonDecreasing := true
	h3GapNonIncreasing := true
	h3WaitStrict, h3GapStrict := 0, 0
	for _, duration := range []string{"60000", "300000", "600000"} {
		for _, load := range []string{"4", "8", "12"} {
			lowHold := pairs[pairKey{"60000", duration, load}]["on"]
			highHold := pairs[pairKey{"600000", duration, load}]["on"]
			lowWait := parseCellFloat(t, lowHold, 8)
			highWait := parseCellFloat(t, highHold, 8)
			lowGap := parseCellFloat(t, lowHold, 10)
			highGap := parseCellFloat(t, highHold, 10)
			if highWait < lowWait-1e-9 {
				h3WaitNonDecreasing = false
			}
			if highGap > lowGap+1e-9 {
				h3GapNonIncreasing = false
			}
			if highWait > lowWait+1e-9 {
				h3WaitStrict++
			}
			if highGap < lowGap-1e-9 {
				h3GapStrict++
			}
		}
	}
	if !h3WaitNonDecreasing || !h3GapNonIncreasing || h3WaitStrict != 4 || h3GapStrict != 4 {
		t.Fatalf("H3 failed: wait=%v/%d gap=%v/%d", h3WaitNonDecreasing, h3WaitStrict, h3GapNonIncreasing, h3GapStrict)
	}

	// H4: zero invariant violations in every run and cell; pinned flat cells.
	for _, row := range runs[1:] {
		if row[15] != "0" || row[16] != "0" || row[17] != "0" {
			t.Fatalf("H4 failed: run row %v", row)
		}
	}
	for _, row := range summary[1:] {
		if row[14] != "0" || row[15] != "0" || row[16] != "0" || row[19] != "pass" {
			t.Fatalf("H4 failed: summary row %v", row)
		}
	}
	// Flat cells are reported as-is: duration 10m and load 4 at 10m are
	// identical across hold levels.
	for _, load := range []string{"4", "8", "12"} {
		if got := pairs[pairKey{"60000", "600000", load}]["on"][8]; got != pairs[pairKey{"600000", "600000", load}]["on"][8] {
			t.Fatalf("flat 10m-duration cell changed at load %s", load)
		}
	}
}

func TestRepeatArtifactsMatch(t *testing.T) {
	pairs := [][2]string{
		{"data/reservation-ablation.csv", "data/reservation-ablation-repeat.csv"},
		{"data/reservation-ablation-runs.csv", "data/reservation-ablation-runs-repeat.csv"},
		{"data/reservation-ablation-reclaim.csv", "data/reservation-ablation-reclaim-repeat.csv"},
	}
	for _, pair := range pairs {
		first, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatal(err)
		}
		repeat, err := os.ReadFile(pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if string(first) != string(repeat) {
			t.Fatalf("H5 failed: %s and %s differ", pair[0], pair[1])
		}
	}
	if got := sha256File(t, "data/reservation-ablation-repeat.csv"); got != summarySHA256 {
		t.Fatalf("repeat summary SHA-256 = %s", got)
	}
	if got := sha256File(t, "data/reservation-ablation-runs-repeat.csv"); got != runsSHA256 {
		t.Fatalf("repeat runs SHA-256 = %s", got)
	}
	if got := sha256File(t, "data/reservation-ablation-reclaim-repeat.csv"); got != reclaimSHA256 {
		t.Fatalf("repeat reclaim SHA-256 = %s", got)
	}
}

func TestSidecarsVerify(t *testing.T) {
	root := filepath.Join("..", "..")
	sidecars := []struct {
		path         string
		artifactPath string
		sha256       string
	}{
		{"data/reservation-ablation-repeat.csv.meta.json", "experiments/reservation-ablation/data/reservation-ablation-repeat.csv", summarySHA256},
		{"data/reservation-ablation-runs-repeat.csv.meta.json", "experiments/reservation-ablation/data/reservation-ablation-runs-repeat.csv", runsSHA256},
		{"data/reservation-ablation-reclaim-repeat.csv.meta.json", "experiments/reservation-ablation/data/reservation-ablation-reclaim-repeat.csv", reclaimSHA256},
	}
	for _, item := range sidecars {
		if err := artifactmeta.Verify(item.path, root); err != nil {
			t.Fatalf("verify %s: %v", item.path, err)
		}
		metadata, err := artifactmeta.Read(item.path)
		if err != nil {
			t.Fatalf("read %s: %v", item.path, err)
		}
		if metadata.Schema != artifactmeta.SchemaVersion {
			t.Fatalf("%s schema = %s", item.path, metadata.Schema)
		}
		if metadata.ArtifactPath != item.artifactPath {
			t.Fatalf("%s artifact_path = %s, want %s", item.path, metadata.ArtifactPath, item.artifactPath)
		}
		if metadata.ArtifactSHA256 != item.sha256 {
			t.Fatalf("%s artifact_sha256 = %s, want %s", item.path, metadata.ArtifactSHA256, item.sha256)
		}
		if metadata.Runner != "experiments/reservation-ablation" {
			t.Fatalf("%s runner = %q", item.path, metadata.Runner)
		}
	}
}

func TestRunnerMatchesRecordedArtifacts(t *testing.T) {
	fixed, err := buildScenario()
	if err != nil {
		t.Fatal(err)
	}
	runs := runGrid(fixed)
	if len(runs) != 1080 {
		t.Fatalf("runGrid rows = %d, want 1080", len(runs))
	}
	directory := t.TempDir()
	runsPath := filepath.Join(directory, "runs.csv")
	if err := writeRunCSV(runsPath, runs); err != nil {
		t.Fatal(err)
	}
	cells := summarizeGrid(runs)
	if len(cells) != 54 {
		t.Fatalf("summarizeGrid rows = %d, want 54", len(cells))
	}
	summaryPath := filepath.Join(directory, "summary.csv")
	if err := writeCellCSV(summaryPath, cells); err != nil {
		t.Fatal(err)
	}
	reclaimRows, err := runReclaimGrid()
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimRows) != 9 {
		t.Fatalf("runReclaimGrid rows = %d, want 9", len(reclaimRows))
	}
	reclaimPath := filepath.Join(directory, "reclaim.csv")
	if err := writeReclaimCSV(reclaimPath, reclaimRows); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{summaryPath, "data/reservation-ablation.csv"},
		{runsPath, "data/reservation-ablation-runs.csv"},
		{reclaimPath, "data/reservation-ablation-reclaim.csv"},
	} {
		fresh, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatal(err)
		}
		recorded, err := os.ReadFile(pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if string(fresh) != string(recorded) {
			t.Fatalf("runner output differs from recorded %s", pair[1])
		}
	}
}

func TestReclaimGridPinned(t *testing.T) {
	records := readCSV(t, "data/reservation-ablation-reclaim.csv")
	if len(records) != 10 {
		t.Fatalf("reclaim rows = %d, want 10 including header", len(records))
	}
	want := [][]string{
		{"idle_after_ms", "heartbeat_delay_ms", "legacy_reclaimed", "legacy_reclaim_probe", "legacy_reclaim_elapsed_ms", "legacy_reclaim_latency_ms", "exact_device_premature_reclaims", "preallocated_premature_reclaims", "protected_premature_reclaims", "verdict"},
		{"1000", "0", "1", "first", "1000", "1000", "0", "0", "0", "pass"},
		{"1000", "1000", "1", "second", "2000", "1000", "0", "0", "0", "pass"},
		{"1000", "3000", "1", "first", "1000", "1000", "0", "0", "0", "pass"},
		{"5000", "0", "1", "first", "5000", "5000", "0", "0", "0", "pass"},
		{"5000", "1000", "1", "second", "6000", "5000", "0", "0", "0", "pass"},
		{"5000", "3000", "1", "second", "8000", "5000", "0", "0", "0", "pass"},
		{"10000", "0", "1", "first", "10000", "10000", "0", "0", "0", "pass"},
		{"10000", "1000", "1", "second", "11000", "10000", "0", "0", "0", "pass"},
		{"10000", "3000", "1", "second", "13000", "10000", "0", "0", "0", "pass"},
	}
	if !reflect.DeepEqual(records, want) {
		t.Fatalf("reclaim CSV = %v, want %v", records, want)
	}
	// R1 criteria derived from the CSV.
	protectedTotal := 0
	for _, row := range records[1:] {
		idleAfter, _ := strconv.ParseInt(row[0], 10, 64)
		heartbeatDelay, _ := strconv.ParseInt(row[1], 10, 64)
		if row[2] != "1" {
			t.Fatalf("legacy not reclaimed: %v", row)
		}
		expectedProbe := "second"
		if heartbeatDelay == 0 || heartbeatDelay > idleAfter {
			expectedProbe = "first"
		}
		if row[3] != expectedProbe {
			t.Fatalf("probe = %s, want %s for %v", row[3], expectedProbe, row)
		}
		latency, _ := strconv.ParseInt(row[5], 10, 64)
		if latency != idleAfter {
			t.Fatalf("latency = %d, want %d for %v", latency, idleAfter, row)
		}
		if row[9] != "pass" {
			t.Fatalf("verdict = %s: %v", row[9], row)
		}
		for _, column := range []int{6, 7, 8} {
			value, _ := strconv.Atoi(row[column])
			protectedTotal += value
		}
	}
	if protectedTotal != 0 {
		t.Fatalf("R1 failed: protected premature reclaims = %d", protectedTotal)
	}
}

func TestRequestSetsAreDeterministicAndStructured(t *testing.T) {
	first := buildRequests(1, 60_000)
	again := buildRequests(1, 60_000)
	if !reflect.DeepEqual(first, again) {
		t.Fatal("request generation is not deterministic")
	}
	if len(first) != requestsPerSeed {
		t.Fatalf("request count = %d, want %d", len(first), requestsPerSeed)
	}
	otherDuration := buildRequests(1, 300_000)
	for index, request := range first {
		if request.ID != otherDuration[index].ID || request.Pod.Slices != otherDuration[index].Pod.Slices ||
			request.Pod.MemoryMiB != otherDuration[index].Pod.MemoryMiB ||
			request.EarliestStartMillis != otherDuration[index].EarliestStartMillis ||
			request.Pod.Priority != otherDuration[index].Pod.Priority ||
			request.Pod.DeadlineMillis != otherDuration[index].Pod.DeadlineMillis ||
			request.TopologyConstraint != otherDuration[index].TopologyConstraint {
			t.Fatalf("duration changed request %d fields", index)
		}
		if index%4 == 0 {
			if request.Pod.Priority != 10 || request.EarliestStartMillis != nowMillis+anchorLeadMillis || request.Pod.DeadlineMillis != 0 {
				t.Fatalf("anchor %d = %+v", index, request)
			}
		} else {
			if request.Pod.Priority != 0 {
				t.Fatalf("non-anchor %d priority = %d", index, request.Pod.Priority)
			}
			if index%2 == 1 && request.Pod.DeadlineMillis != nowMillis+deadlineOffsetMillis {
				t.Fatalf("deadline-bearing %d deadline = %d", index, request.Pod.DeadlineMillis)
			}
		}
		if index%5 == 2 && request.TopologyConstraint.Node != "node-b" {
			t.Fatalf("constrained request %d constraint = %+v", index, request.TopologyConstraint)
		}
		if index%5 != 2 && request.TopologyConstraint != (topology.Constraint{}) {
			t.Fatalf("unexpected constraint on %d", index)
		}
	}
}

func TestMetricFormulasAndNegativeDetectors(t *testing.T) {
	commitments := []reservation.Commitment{{
		CardID: "card-a", StartMillis: 200, EndMillis: 400,
	}}
	if got := idleGapUsed(100, 100, "card-a", commitments); got != 100 {
		t.Fatalf("idleGapUsed before commitment = %d, want 100", got)
	}
	if got := idleGapUsed(150, 100, "card-a", commitments); got != 0 {
		t.Fatalf("idleGapUsed overlapping commitment = %d, want 0", got)
	}
	if got := idleGapUsed(100, 100, "card-b", commitments); got != 0 {
		t.Fatalf("idleGapUsed other card = %d, want 0", got)
	}
	if got := idleGapUsed(250, 50, "card-a", commitments); got != 0 {
		t.Fatalf("idleGapUsed after commitment start = %d, want 0", got)
	}

	horizonEnd := nowMillis + horizonMillis
	unbounded := liveLeaseIntervals(model.Lease{
		ID: "unbounded", Placement: model.Placement{CardID: "card-a"}, State: model.LeaseActive,
		StartMillis: nowMillis - 1_000, ActivationMillis: nowMillis - 1_000,
		ScheduledEndMillis: nowMillis + 900_000, Slices: 4, MemoryMiB: 8_192, DeviceID: "node-a/gpu-0",
	}, horizonEnd)
	if len(unbounded) != 1 || unbounded[0].endMillis != horizonEnd || !unbounded[0].activeUnbounded {
		t.Fatalf("unbounded active interval = %+v", unbounded)
	}
	bounded := liveLeaseIntervals(model.Lease{
		ID: "bounded", Placement: model.Placement{CardID: "card-a"}, State: model.LeaseActive,
		StartMillis: nowMillis - 1_000, ActivationMillis: nowMillis - 1_000,
		HardEndMillis: nowMillis + 180_000, Slices: 2, MemoryMiB: 4_096,
	}, horizonEnd)
	if len(bounded) != 1 || bounded[0].endMillis != nowMillis+180_000 || bounded[0].activeUnbounded {
		t.Fatalf("bounded active interval = %+v", bounded)
	}
	pending := liveLeaseIntervals(model.Lease{
		ID: "pending", Placement: model.Placement{CardID: "card-a"}, State: model.LeasePending,
		StartMillis: nowMillis - 10_000, ScheduledEndMillis: nowMillis + 600_000, Slices: 2, MemoryMiB: 4_096,
	}, horizonEnd)
	if len(pending) != 1 || pending[0].startMillis != nowMillis || pending[0].endMillis != nowMillis+600_000 {
		t.Fatalf("pending interval = %+v", pending)
	}
	if terminal := liveLeaseIntervals(model.Lease{State: model.LeaseReleased, Placement: model.Placement{CardID: "card-a"}}, horizonEnd); len(terminal) != 0 {
		t.Fatalf("terminal lease produced intervals: %+v", terminal)
	}

	fixed, err := buildScenario()
	if err != nil {
		t.Fatal(err)
	}
	options := planOptions(backfillArm{name: "on"}, 60_000, fixed)
	// An unbounded active lease on a full card must make any booking there a
	// capacity and active-unbounded violation.
	badUnbounded := reservation.Booking{
		RequestID: "bad-unbounded", Pod: model.Pod{ID: "ns/bad-unbounded", Slices: 1, MemoryMiB: 2_048},
		Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		PoolID:    "node-a", DeviceID: "gpu-0", StartMillis: nowMillis, EndMillis: nowMillis + 60_000,
	}
	overlap, active := checkOccupancyAndOverlap(fixed, options, []reservation.Booking{badUnbounded})
	if overlap == 0 || active == 0 {
		t.Fatalf("unbounded booking not detected: overlap=%d active=%d", overlap, active)
	}
	// An exact-device conflict with the input commitment on node-b/card-0 must
	// be detected without claiming an active-unbounded violation.
	badCommitment := reservation.Booking{
		RequestID: "bad-commitment", Pod: model.Pod{ID: "ns/bad-commitment", Slices: 1, MemoryMiB: 2_048},
		Placement: model.Placement{Node: "node-b", CardID: "node-b/card-0"},
		PoolID:    "node-b", DeviceID: "gpu-2", StartMillis: nowMillis + 120_000, EndMillis: nowMillis + 180_000,
	}
	overlap, active = checkOccupancyAndOverlap(fixed, options, []reservation.Booking{badCommitment})
	if overlap == 0 || active != 0 {
		t.Fatalf("commitment conflict detection = overlap %d active %d", overlap, active)
	}
	// A booking in the gap before that commitment is clean.
	cleanBooking := reservation.Booking{
		RequestID: "clean", Pod: model.Pod{ID: "ns/clean", Slices: 1, MemoryMiB: 2_048},
		Placement: model.Placement{Node: "node-b", CardID: "node-b/card-0"},
		PoolID:    "node-b", DeviceID: "gpu-2", StartMillis: nowMillis, EndMillis: nowMillis + 60_000,
	}
	overlap, active = checkOccupancyAndOverlap(fixed, options, []reservation.Booking{cleanBooking})
	if overlap != 0 || active != 0 {
		t.Fatalf("clean booking = overlap %d active %d", overlap, active)
	}

	requests := buildRequests(1, 60_000)[:4]
	bookings, errs := reservation.Plan(requests, options)
	if len(errs) != 0 || len(bookings) != 4 {
		t.Fatalf("plan for consistency test = %d bookings, %v errors", len(bookings), errs)
	}
	if violations := checkConsistency(requests, bookings, errs, options, fixed); violations != 0 {
		t.Fatalf("real planning consistency violations = %d", violations)
	}
	tampered := append([]reservation.Booking(nil), bookings...)
	tampered[0].RequestedLeadMillis++
	if violations := checkConsistency(requests, tampered, errs, options, fixed); violations == 0 {
		t.Fatal("consistency checker missed tampered requested lead")
	}
	tampered = append([]reservation.Booking(nil), bookings...)
	tampered[0].HoldStartMillis++
	if violations := checkConsistency(requests, tampered, errs, options, fixed); violations == 0 {
		t.Fatal("consistency checker missed tampered hold start")
	}

	// Utilization and coverage formula on a hand-computed interval split.
	card := model.Card{ID: "card-formula", Node: "node-a", SliceCount: 4, MemoryMiB: 8_000}
	formulaScenario := scenario{
		cards: []model.Card{card},
		leases: []model.Lease{{
			ID: "pending-formula", Placement: model.Placement{Node: "node-a", CardID: "card-formula"},
			State: model.LeasePending, StartMillis: nowMillis, ScheduledEndMillis: nowMillis + 500,
			Slices: 2, MemoryMiB: 1_000,
		}},
	}
	formulaBookings := []reservation.Booking{{
		RequestID: "formula", Pod: model.Pod{ID: "ns/formula", Slices: 1, MemoryMiB: 100},
		Placement:   model.Placement{Node: "node-a", CardID: "card-formula"},
		StartMillis: nowMillis + 100, EndMillis: nowMillis + 300,
	}}
	utilization, coverage := computeUtilization(formulaScenario, formulaBookings, nowMillis, nowMillis+1_000)
	if math.Abs(utilization-30.0) > 1e-9 {
		t.Fatalf("utilization = %f, want 30", utilization)
	}
	if math.Abs(coverage-6.666666666666667) > 1e-6 {
		t.Fatalf("coverage = %f, want 6.666667", coverage)
	}
}

func TestUnboundedActiveLeaseBlocks(t *testing.T) {
	card := freshCard("node-a/card-0", "node-a")
	activeLease := model.Lease{
		ID: "active-unbounded", Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		State: model.LeaseActive, StartMillis: nowMillis, ActivationMillis: nowMillis,
		ScheduledStartMillis: nowMillis, ScheduledEndMillis: nowMillis + 900_000,
		Slices: 4, MemoryMiB: 8_192, DeviceID: "node-a/gpu-0", Source: "dra",
	}
	device := placement.Device{
		PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0",
		CapacitySlices: 4, CapacityMemoryMiB: 8_192, Healthy: true,
	}
	fixed := scenario{
		cards:   []model.Card{card},
		devices: []placement.Device{device},
		leases:  []model.Lease{activeLease},
	}
	request := reservation.Request{
		ID: "r1", Pod: model.Pod{ID: "ns/r1", Slices: 1, MemoryMiB: 2_048, DurationMillis: 60_000},
		EarliestStartMillis: nowMillis, DurationMillis: 60_000,
	}
	options := planOptions(backfillArm{name: "on"}, 60_000, fixed)
	bookings, errs := reservation.Plan([]reservation.Request{request}, options)
	if len(bookings) != 0 || len(errs) != 1 || !errors.Is(errs[0], reservation.ErrNoCapacity) {
		t.Fatalf("unbounded active lease did not block: bookings=%+v errs=%v", bookings, errs)
	}
	boundedLease := activeLease
	boundedLease.HardEndMillis = nowMillis + 180_000
	fixed.leases = []model.Lease{boundedLease}
	options = planOptions(backfillArm{name: "on"}, 60_000, fixed)
	bookings, errs = reservation.Plan([]reservation.Request{request}, options)
	if len(errs) != 0 || len(bookings) != 1 {
		t.Fatalf("hard-end lease did not release: bookings=%+v errs=%v", bookings, errs)
	}
	if bookings[0].StartMillis != nowMillis+180_000 {
		t.Fatalf("bounded booking start = %d, want %d", bookings[0].StartMillis, nowMillis+180_000)
	}
}
