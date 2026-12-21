package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"reflect"
	"sort"
	"strconv"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/experiments/internal/artifactmeta"
)

const frozenCSVSHA256 = "4fb263ffde621b5ee0c9b878cae6abc544c720865439173fd0366c05a0796ad4"

func TestFrozenCriteria(t *testing.T) {
	basePath := "data/deadline-queue.csv"
	repeatPath := "data/deadline-queue-repeat.csv"
	baseData, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(baseData)
	if got := hex.EncodeToString(digest[:]); got != frozenCSVSHA256 {
		t.Fatalf("raw CSV SHA-256 = %s; rerun the experiment before editing the test", got)
	}
	repeatData, err := os.ReadFile(repeatPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(baseData) != string(repeatData) {
		t.Fatal("H5 failed: base CSV and repeat CSV differ")
	}
	repeatDigest := sha256.Sum256(repeatData)
	if got := hex.EncodeToString(repeatDigest[:]); got != frozenCSVSHA256 {
		t.Fatalf("repeat CSV SHA-256 = %s, want %s", got, frozenCSVSHA256)
	}

	header, rows := readRows(t, basePath)
	wantHeader := []string{
		"load", "gang_mix", "priority_mix", "arm", "seed", "requests", "pods",
		"started", "completed", "startup_failures", "deadline_misses",
		"jct_p50_ticks", "jct_p95_ticks", "max_wait_ticks", "p95_wait_ticks",
		"hol_blocked_ticks", "low_priority_pods", "low_priority_max_wait_ticks",
		"low_priority_starvation_count", "throughput_pods_per_tick",
		"tenant_share_dev_pp", "active_tenant_share_dev_pp", "invariant_violations",
	}
	checkHeader(t, header, wantHeader)
	if len(rows) != 1_200 {
		t.Fatalf("data rows = %d, want 1200", len(rows))
	}

	byCell := make(map[string][]map[string]string)
	byKey := make(map[string]map[string]string, len(rows))
	for _, row := range rows {
		if len(row) != len(wantHeader) {
			t.Fatalf("row has %d columns, want %d: %v", len(row), len(wantHeader), row)
		}
		load, gangMix, priorityMix, arm, seed := row["load"], row["gang_mix"], row["priority_mix"], row["arm"], row["seed"]
		if !knownValue(load, "light", "medium", "tight") ||
			!knownValue(gangMix, "none", "gang25") ||
			!knownValue(priorityMix, "uniform", "skewed") ||
			!knownValue(arm, "fifo", "priority", "aging", "edf", "protected_front_model") {
			t.Fatalf("unknown grid cell %s/%s/%s/%s", load, gangMix, priorityMix, arm)
		}
		seedNumber, err := strconv.Atoi(seed)
		if err != nil || seedNumber < 1 || seedNumber > 20 {
			t.Fatalf("bad seed %q", seed)
		}
		key := load + "/" + gangMix + "/" + priorityMix + "/" + arm + "/" + seed
		if _, duplicate := byKey[key]; duplicate {
			t.Fatalf("duplicate cell %s", key)
		}
		byKey[key] = row
		cell := load + "/" + gangMix + "/" + priorityMix + "/" + arm
		byCell[cell] = append(byCell[cell], row)

		if row["startup_failures"] != "0" || row["invariant_violations"] != "0" {
			t.Fatalf("non-zero safety metric in %s: startup=%s invariant=%s", key, row["startup_failures"], row["invariant_violations"])
		}
		if row["tenant_share_dev_pp"] != "0.000" {
			t.Fatalf("endpoint tenant share deviation in %s = %s, want 0.000", key, row["tenant_share_dev_pp"])
		}
		wantPods, wantRequests := 1_000, 1_000
		if load == "light" {
			wantPods, wantRequests = 500, 500
		}
		if gangMix == "gang25" {
			wantRequests = wantPods * 4 / 5
		}
		if row["pods"] != strconv.Itoa(wantPods) || row["requests"] != strconv.Itoa(wantRequests) {
			t.Fatalf("trace sizes in %s = pods %s requests %s, want %d/%d", key, row["pods"], row["requests"], wantPods, wantRequests)
		}
	}
	if len(byKey) != 1_200 {
		t.Fatalf("unique keys = %d, want 1200", len(byKey))
	}
	for _, load := range []string{"light", "medium", "tight"} {
		for _, gangMix := range []string{"none", "gang25"} {
			for _, priorityMix := range []string{"uniform", "skewed"} {
				for _, arm := range []string{"fifo", "priority", "aging", "edf", "protected_front_model"} {
					cell := load + "/" + gangMix + "/" + priorityMix + "/" + arm
					if len(byCell[cell]) != 20 {
						t.Fatalf("cell %s has %d seeds, want 20", cell, len(byCell[cell]))
					}
				}
			}
		}
	}

	// V3: protected_front_model equals fifo wherever no gang exists.
	for key, row := range byKey {
		parts := splitKey(key)
		if parts[1] != "none" || parts[3] != "fifo" {
			continue
		}
		protected := byKey[parts[0]+"/"+parts[1]+"/"+parts[2]+"/protected_front_model/"+parts[4]]
		for _, column := range wantHeader {
			if column == "arm" {
				continue
			}
			if row[column] != protected[column] {
				t.Fatalf("V3 mismatch %s column %s: fifo=%s protected=%s", key, column, row[column], protected[column])
			}
		}
	}

	// H1: not supported. Protected front is lower only in the skewed cell and
	// higher in the uniform cell.
	h1UniformFIFO := cellMean(t, byCell, "tight/gang25/uniform/fifo", "hol_blocked_ticks")
	h1UniformProtected := cellMean(t, byCell, "tight/gang25/uniform/protected_front_model", "hol_blocked_ticks")
	h1SkewedFIFO := cellMean(t, byCell, "tight/gang25/skewed/fifo", "hol_blocked_ticks")
	h1SkewedProtected := cellMean(t, byCell, "tight/gang25/skewed/protected_front_model", "hol_blocked_ticks")
	if h1UniformFIFO != 0.0 || h1UniformProtected != 0.05 || h1SkewedFIFO != 0.05 || h1SkewedProtected != 0.0 {
		t.Fatalf("H1 means = %f/%f and %f/%f, want 0/0.05 and 0.05/0", h1UniformFIFO, h1UniformProtected, h1SkewedFIFO, h1SkewedProtected)
	}
	if h1UniformProtected < h1UniformFIFO && h1SkewedProtected < h1SkewedFIFO {
		t.Fatal("H1 unexpectedly supported")
	}
	checkPaired(t, byCell, "tight/gang25/uniform/fifo", "tight/gang25/uniform/protected_front_model", "hol_blocked_ticks", true, "0/19/1")
	checkPaired(t, byCell, "tight/gang25/skewed/fifo", "tight/gang25/skewed/protected_front_model", "hol_blocked_ticks", true, "1/19/0")

	// H2: supported. Aging lowers low-priority starvation against priority.
	for _, gangMix := range []string{"none", "gang25"} {
		priorityMean := cellMean(t, byCell, "tight/"+gangMix+"/skewed/priority", "low_priority_starvation_count")
		agingMean := cellMean(t, byCell, "tight/"+gangMix+"/skewed/aging", "low_priority_starvation_count")
		if !(agingMean < priorityMean) {
			t.Fatalf("H2 not supported for %s: aging=%f priority=%f", gangMix, agingMean, priorityMean)
		}
		checkPaired(t, byCell, "tight/"+gangMix+"/skewed/priority", "tight/"+gangMix+"/skewed/aging", "low_priority_starvation_count", true, "20/0/0")
	}
	if got := cellMean(t, byCell, "tight/none/skewed/priority", "low_priority_starvation_count"); got != 569.35 {
		t.Fatalf("tight/none/skewed priority starvation = %f, want 569.35", got)
	}
	if got := cellMean(t, byCell, "tight/none/skewed/aging", "low_priority_starvation_count"); got != 489.65 {
		t.Fatalf("tight/none/skewed aging starvation = %f, want 489.65", got)
	}
	if got := cellMean(t, byCell, "tight/gang25/skewed/priority", "low_priority_starvation_count"); got != 561.6 {
		t.Fatalf("tight/gang25/skewed priority starvation = %f, want 561.6", got)
	}
	if got := cellMean(t, byCell, "tight/gang25/skewed/aging", "low_priority_starvation_count"); got != 483.7 {
		t.Fatalf("tight/gang25/skewed aging starvation = %f, want 483.7", got)
	}

	// H3: supported in all four tight cells against FIFO.
	wantH3 := map[string][2]float64{
		"tight/none/uniform":   {314.8, 1.2},
		"tight/none/skewed":    {315.7, 0.3},
		"tight/gang25/uniform": {311.25, 97.35},
		"tight/gang25/skewed":  {311.1, 98.2},
	}
	for cellPrefix, want := range wantH3 {
		fifoMean := cellMean(t, byCell, cellPrefix+"/fifo", "deadline_misses")
		edfMean := cellMean(t, byCell, cellPrefix+"/edf", "deadline_misses")
		if !(edfMean < fifoMean) {
			t.Fatalf("H3 not supported for %s: edf=%f fifo=%f", cellPrefix, edfMean, fifoMean)
		}
		if fifoMean != want[0] || edfMean != want[1] {
			t.Fatalf("H3 %s = fifo %f edf %f, want %v", cellPrefix, fifoMean, edfMean, want)
		}
		checkPaired(t, byCell, cellPrefix+"/fifo", cellPrefix+"/edf", "deadline_misses", true, "20/0/0")
	}

	// H4: not supported. Protected front has slightly lower deadline misses in
	// both tight gang cells, opposite to the pre-registered non-reduction.
	for _, priorityMix := range []string{"uniform", "skewed"} {
		fifoMean := cellMean(t, byCell, "tight/gang25/"+priorityMix+"/fifo", "deadline_misses")
		protectedMean := cellMean(t, byCell, "tight/gang25/"+priorityMix+"/protected_front_model", "deadline_misses")
		if protectedMean >= fifoMean {
			t.Fatalf("H4 unexpectedly supported for %s: protected=%f fifo=%f", priorityMix, protectedMean, fifoMean)
		}
	}
	if got := cellMean(t, byCell, "tight/gang25/uniform/fifo", "deadline_misses"); got != 311.25 {
		t.Fatalf("tight/gang25/uniform fifo deadline misses = %f, want 311.25", got)
	}
	if got := cellMean(t, byCell, "tight/gang25/uniform/protected_front_model", "deadline_misses"); got != 310.95 {
		t.Fatalf("tight/gang25/uniform protected deadline misses = %f, want 310.95", got)
	}
	if got := cellMean(t, byCell, "tight/gang25/skewed/fifo", "deadline_misses"); got != 311.1 {
		t.Fatalf("tight/gang25/skewed fifo deadline misses = %f, want 311.1", got)
	}
	if got := cellMean(t, byCell, "tight/gang25/skewed/protected_front_model", "deadline_misses"); got != 310.05 {
		t.Fatalf("tight/gang25/skewed protected deadline misses = %f, want 310.05", got)
	}

	// Exact pinned rows.
	pins := []struct {
		key     string
		columns map[string]string
	}{
		{
			key: "light/none/uniform/fifo/1",
			columns: map[string]string{
				"requests": "500", "pods": "500", "started": "500", "completed": "500",
				"deadline_misses": "0", "jct_p50_ticks": "6.000", "jct_p95_ticks": "10.000",
				"max_wait_ticks": "0", "p95_wait_ticks": "0", "hol_blocked_ticks": "0",
				"low_priority_pods": "500", "low_priority_max_wait_ticks": "0",
				"low_priority_starvation_count": "0", "throughput_pods_per_tick": "8.333",
				"tenant_share_dev_pp": "0.000", "active_tenant_share_dev_pp": "5.458",
			},
		},
		{
			key: "tight/gang25/skewed/fifo/1",
			columns: map[string]string{
				"requests": "800", "pods": "1000", "started": "1000", "completed": "1000",
				"deadline_misses": "343", "jct_p50_ticks": "21.000", "jct_p95_ticks": "34.000",
				"max_wait_ticks": "29", "p95_wait_ticks": "27", "hol_blocked_ticks": "0",
				"low_priority_pods": "671", "low_priority_max_wait_ticks": "29",
				"low_priority_starvation_count": "300", "throughput_pods_per_tick": "16.667",
				"tenant_share_dev_pp": "0.000", "active_tenant_share_dev_pp": "5.439",
			},
		},
		{
			key: "tight/gang25/uniform/edf/1",
			columns: map[string]string{
				"requests": "800", "pods": "1000", "started": "1000", "completed": "1000",
				"deadline_misses": "162", "jct_p50_ticks": "17.000", "jct_p95_ticks": "38.000",
				"max_wait_ticks": "31", "p95_wait_ticks": "30", "hol_blocked_ticks": "0",
				"low_priority_pods": "1000", "low_priority_max_wait_ticks": "31",
				"low_priority_starvation_count": "356", "throughput_pods_per_tick": "16.667",
				"tenant_share_dev_pp": "0.000", "active_tenant_share_dev_pp": "14.468",
			},
		},
		{
			key: "tight/gang25/skewed/protected_front_model/1",
			columns: map[string]string{
				"requests": "800", "pods": "1000", "started": "1000", "completed": "1000",
				"deadline_misses": "340", "jct_p50_ticks": "21.000", "jct_p95_ticks": "34.000",
				"max_wait_ticks": "29", "p95_wait_ticks": "27", "hol_blocked_ticks": "0",
				"low_priority_pods": "671", "low_priority_max_wait_ticks": "29",
				"low_priority_starvation_count": "299", "throughput_pods_per_tick": "16.667",
				"tenant_share_dev_pp": "0.000", "active_tenant_share_dev_pp": "6.269",
			},
		},
		{
			key: "medium/none/skewed/fifo/1",
			columns: map[string]string{
				"requests": "1000", "pods": "1000", "started": "1000", "completed": "1000",
				"deadline_misses": "23", "jct_p50_ticks": "8.000", "jct_p95_ticks": "13.000",
				"max_wait_ticks": "4", "p95_wait_ticks": "4", "hol_blocked_ticks": "0",
				"low_priority_pods": "678", "low_priority_max_wait_ticks": "4",
				"low_priority_starvation_count": "0", "throughput_pods_per_tick": "16.667",
				"tenant_share_dev_pp": "0.000", "active_tenant_share_dev_pp": "3.105",
			},
		},
	}
	for _, pin := range pins {
		row, ok := byKey[pin.key]
		if !ok {
			t.Fatalf("missing pinned row %s", pin.key)
		}
		for column, want := range pin.columns {
			if row[column] != want {
				t.Fatalf("%s column %s = %s, want %s", pin.key, column, row[column], want)
			}
		}
	}
}

func TestSidecarsVerify(t *testing.T) {
	for _, sidecar := range []string{
		"data/deadline-queue.csv.meta.json",
		"data/deadline-queue-repeat.csv.meta.json",
	} {
		if err := artifactmeta.Verify(sidecar, "../.."); err != nil {
			t.Fatalf("sidecar %s: %v", sidecar, err)
		}
	}
}

func TestOrderingPolicies(t *testing.T) {
	requests := []request{
		{ID: "r-old-low", Arrival: 0, Priority: 0, Deadline: 20, LatestStart: 14},
		{ID: "r-early", Arrival: 1, Priority: 0, Deadline: 12, LatestStart: 10},
		{ID: "r-high", Arrival: 25, Priority: 2, Deadline: 0},
		{ID: "r-mid", Arrival: 10, Priority: 1, Deadline: 12, LatestStart: 9},
		{ID: "r-also-early", Arrival: 1, Priority: 0, Deadline: 0},
	}
	order := func(arm string, now int) []string {
		indexes := make([]int, len(requests))
		for i := range indexes {
			indexes[i] = i
		}
		sort.SliceStable(indexes, func(i, j int) bool {
			return requestLess(arm, requests[indexes[i]], requests[indexes[j]], now)
		})
		ids := make([]string, len(indexes))
		for i, index := range indexes {
			ids[i] = requests[index].ID
		}
		return ids
	}
	wantFIFO := []string{"r-old-low", "r-also-early", "r-early", "r-mid", "r-high"}
	if got := order("fifo", 10); !reflect.DeepEqual(got, wantFIFO) {
		t.Fatalf("fifo order = %v, want %v", got, wantFIFO)
	}
	if got := order("protected_front_model", 10); !reflect.DeepEqual(got, wantFIFO) {
		t.Fatalf("protected_front_model order = %v, want %v", got, wantFIFO)
	}
	wantPriority := []string{"r-high", "r-mid", "r-old-low", "r-also-early", "r-early"}
	if got := order("priority", 10); !reflect.DeepEqual(got, wantPriority) {
		t.Fatalf("priority order = %v, want %v", got, wantPriority)
	}
	// At now=10 priority-2 r-high still leads; at now=30 r-old-low has waited
	// 30 ticks (score 30) and overtakes r-high (score 25).
	wantAgingEarly := []string{"r-high", "r-old-low", "r-mid", "r-also-early", "r-early"}
	if got := order("aging", 10); !reflect.DeepEqual(got, wantAgingEarly) {
		t.Fatalf("aging order at now=10 = %v, want %v", got, wantAgingEarly)
	}
	wantAgingLate := []string{"r-old-low", "r-mid", "r-also-early", "r-early", "r-high"}
	if got := order("aging", 30); !reflect.DeepEqual(got, wantAgingLate) {
		t.Fatalf("aging order at now=30 = %v, want %v", got, wantAgingLate)
	}
	wantEDF := []string{"r-mid", "r-early", "r-old-low", "r-high", "r-also-early"}
	if got := order("edf", 10); !reflect.DeepEqual(got, wantEDF) {
		t.Fatalf("edf order = %v, want %v", got, wantEDF)
	}
}

func TestTraceDeterministicAndStructure(t *testing.T) {
	for _, load := range loads {
		for _, gangMix := range gangMixes {
			for _, priorityMix := range priorityMixes {
				tr := buildTrace(load, gangMix, priorityMix, 1)
				again := buildTrace(load, gangMix, priorityMix, 1)
				if !reflect.DeepEqual(tr, again) {
					t.Fatalf("trace not deterministic for %s/%s/%s", load.name, gangMix, priorityMix)
				}
				if len(tr.Pods) != load.pods {
					t.Fatalf("%s pods = %d, want %d", load.name, len(tr.Pods), load.pods)
				}
				gangRequests := 0
				gangPods := 0
				seenIndexes := make(map[int]bool, load.pods)
				tenantCounts := make(map[string]int)
				for podIndex, tracePod := range tr.Pods {
					if tracePod.Pod.ID != fmt.Sprintf("pod-%04d", podIndex) {
						t.Fatalf("pod ID %q at index %d", tracePod.Pod.ID, podIndex)
					}
					if tracePod.Arrival < 0 || tracePod.Arrival >= arrivalTicks {
						t.Fatalf("pod %s arrival %d out of range", tracePod.Pod.ID, tracePod.Arrival)
					}
					if tracePod.Pod.Slices != 1 || tracePod.Pod.MemoryMiB <= 0 {
						t.Fatalf("pod %s malformed: %+v", tracePod.Pod.ID, tracePod.Pod)
					}
					if tracePod.Duration < 2 || tracePod.Duration > 10 {
						t.Fatalf("pod %s duration %d", tracePod.Pod.ID, tracePod.Duration)
					}
					if priorityMix == "uniform" && tracePod.Pod.Priority != 0 {
						t.Fatalf("uniform priority pod %s priority %d", tracePod.Pod.ID, tracePod.Pod.Priority)
					}
					tenantCounts[tracePod.Pod.Tenant]++
				}
				lastArrival := -1
				for _, request := range tr.Requests {
					if request.Arrival < lastArrival {
						t.Fatalf("requests not sorted by arrival in %s/%s/%s", load.name, gangMix, priorityMix)
					}
					lastArrival = request.Arrival
					if len(request.PodIndexes) > 1 {
						gangRequests++
						gangPods += len(request.PodIndexes)
						if len(request.PodIndexes) != gangSize {
							t.Fatalf("gang size = %d, want %d", len(request.PodIndexes), gangSize)
						}
					}
					for _, podIndex := range request.PodIndexes {
						if seenIndexes[podIndex] {
							t.Fatalf("pod index %d used twice", podIndex)
						}
						seenIndexes[podIndex] = true
						if tr.Pods[podIndex].Pod.Priority != request.Priority {
							t.Fatalf("request priority mismatch for pod %d", podIndex)
						}
						if tr.Pods[podIndex].Arrival != request.Arrival {
							t.Fatalf("request arrival mismatch for pod %d", podIndex)
						}
					}
				}
				if len(seenIndexes) != load.pods {
					t.Fatalf("covered pods = %d, want %d", len(seenIndexes), load.pods)
				}
				wantGangPods := 0
				if gangMix == "gang25" {
					wantGangPods = load.pods / 4
					if gangPods != wantGangPods || gangRequests == 0 {
						t.Fatalf("%s/%s gang pods = %d in %d gangs, want %d", load.name, gangMix, gangPods, gangRequests, wantGangPods)
					}
					wantRequests := load.pods * 4 / 5
					if len(tr.Requests) != wantRequests {
						t.Fatalf("%s gang requests = %d, want %d", load.name, len(tr.Requests), wantRequests)
					}
				} else if gangPods != 0 || len(tr.Requests) != load.pods {
					t.Fatalf("%s/%s unexpected gangs=%d requests=%d", load.name, gangMix, gangPods, len(tr.Requests))
				}
				if tenantCounts["a"]*2 != load.pods || tenantCounts["b"]*10 != load.pods*3 || tenantCounts["c"]*5 != load.pods {
					t.Fatalf("%s tenant counts = %v, want 50/30/20", load.name, tenantCounts)
				}
			}
		}
	}
}

func TestPercentilesUseRoundedIndex(t *testing.T) {
	p50, p95 := percentiles([]float64{10, 20, 30, 40, 50})
	if p50 != 30 || p95 != 50 {
		t.Fatalf("rounded-index percentiles = %v/%v, want 30/50", p50, p95)
	}
	if p50, p95 := percentiles(nil); p50 != 0 || p95 != 0 {
		t.Fatalf("empty percentiles = %v/%v, want 0", p50, p95)
	}
}

func readRows(t *testing.T, path string) ([]string, []map[string]string) {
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
		t.Fatal("empty CSV")
	}
	header := records[0]
	rows := make([]map[string]string, 0, len(records)-1)
	for _, record := range records[1:] {
		if len(record) != len(header) {
			t.Fatalf("record has %d columns, want %d", len(record), len(header))
		}
		row := make(map[string]string, len(header))
		for i, name := range header {
			row[name] = record[i]
		}
		rows = append(rows, row)
	}
	return header, rows
}

func checkHeader(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("header = %v, want %v", got, want)
	}
}

func knownValue(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func splitKey(key string) []string {
	parts := make([]string, 0, 5)
	start := 0
	for i := 0; i < len(key); i++ {
		if key[i] == '/' {
			parts = append(parts, key[start:i])
			start = i + 1
		}
	}
	parts = append(parts, key[start:])
	return parts
}

func cellMean(t *testing.T, byCell map[string][]map[string]string, cell, column string) float64 {
	t.Helper()
	rows := byCell[cell]
	if len(rows) == 0 {
		t.Fatalf("missing cell %s", cell)
	}
	sum := 0.0
	for _, row := range rows {
		value, err := strconv.ParseFloat(row[column], 64)
		if err != nil {
			t.Fatalf("%s column %s value %q: %v", cell, column, row[column], err)
		}
		sum += value
	}
	return math.Round(sum/float64(len(rows))*1e6) / 1e6
}

func checkPaired(t *testing.T, byCell map[string][]map[string]string, baseCell, armCell, column string, lowerBetter bool, want string) {
	t.Helper()
	baseRows := byCell[baseCell]
	armRows := byCell[armCell]
	baseBySeed := make(map[string]string, len(baseRows))
	for _, row := range baseRows {
		baseBySeed[row["seed"]] = row[column]
	}
	better, ties, worse := 0, 0, 0
	for _, row := range armRows {
		baseValue, ok := baseBySeed[row["seed"]]
		if !ok {
			t.Fatalf("missing baseline seed %s for %s", row["seed"], armCell)
		}
		armValue, err := strconv.ParseFloat(row[column], 64)
		if err != nil {
			t.Fatal(err)
		}
		baseNumber, err := strconv.ParseFloat(baseValue, 64)
		if err != nil {
			t.Fatal(err)
		}
		diff := armValue - baseNumber
		switch {
		case math.Abs(diff) < 1e-9:
			ties++
		case (diff < 0) == lowerBetter:
			better++
		default:
			worse++
		}
	}
	got := fmt.Sprintf("%d/%d/%d", better, ties, worse)
	if got != want {
		t.Fatalf("paired direction %s vs %s on %s = %s, want %s", armCell, baseCell, column, got, want)
	}
}
