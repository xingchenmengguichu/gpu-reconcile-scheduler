package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"math"
	"os"
	"strconv"
	"testing"
)

const (
	stalenessCSVPath       = "data/gate-sensitivity.csv"
	stalenessRepeatCSVPath = "data/gate-sensitivity-repeat.csv"
	weightCSVPath          = "data/weight-sensitivity.csv"
	weightRepeatCSVPath    = "data/weight-sensitivity-repeat.csv"

	stalenessCSVSHA256 = "d1d64629bf6a921f72fa017519bc2590de8da164b139ccb668e23826f8efcdde"
	weightCSVSHA256    = "fda7bd2b284c57c900fe0480936433e2792d25dfb8ae521155b32c6dd756126b"
)

var stalenessCountColumns = []string{
	"trials", "unsafe", "margin_band", "safe",
	"false_admit", "margin_band_reject", "margin_band_accept",
	"true_shortfall_reject", "false_reject",
	"stale_trials", "stale_accept", "old_sample_accept",
	"stale_telemetry_rejects", "declared_stale_rejects", "measured_shortfall_rejects",
	"accepted",
}

var weightMetricColumns = []string{
	"started", "startup_failures", "completed", "deadline_misses",
	"jct_p50_ticks", "jct_p95_ticks", "slice_fill_peak_pct", "mem_fill_peak_pct",
	"cards_used_peak", "pods_per_card_peak",
}

type stalenessLookup struct {
	checkMode            string
	noiseSigmaMiB        int
	maxAgeMillis         int
	declaredMaxAgeMillis int
	ageCase              string
	gapPercent           int
	marginMiB            int
}

type weightLookup struct {
	load      string
	seed      int
	weightSet string
}

// TestFrozenCriteria pins both deterministic CSVs to the pre-registered
// hypotheses, exact cells, and verdicts in README.md.
func TestFrozenCriteria(t *testing.T) {
	if got := fileSHA256(t, stalenessCSVPath); got != stalenessCSVSHA256 {
		t.Fatalf("%s SHA-256 = %s; rerun the experiment before editing the test", stalenessCSVPath, got)
	}
	if got := fileSHA256(t, weightCSVPath); got != weightCSVSHA256 {
		t.Fatalf("%s SHA-256 = %s; rerun the experiment before editing the test", weightCSVPath, got)
	}
	checkStalenessFrozenCriteria(t)
	checkWeightFrozenCriteria(t)
}

func checkStalenessFrozenCriteria(t *testing.T) {
	t.Helper()
	header, rows := readCSVFile(t, stalenessCSVPath)
	checkHeader(t, header, stalenessHeader)
	if len(rows) != 1_440 {
		t.Fatalf("staleness data rows = %d, want 1440", len(rows))
	}
	index := headerIndex(t, header)
	cells := make(map[stalenessLookup][]string, len(rows))
	for _, row := range rows {
		lookup := stalenessLookup{
			checkMode:            row[index["check_mode"]],
			noiseSigmaMiB:        parseInteger(t, row, index, "noise_sigma_mib"),
			maxAgeMillis:         parseInteger(t, row, index, "max_age_millis"),
			declaredMaxAgeMillis: parseInteger(t, row, index, "declared_max_age_millis"),
			ageCase:              row[index["age_case"]],
			gapPercent:           parseInteger(t, row, index, "gap_percent"),
			marginMiB:            parseInteger(t, row, index, "margin_mib"),
		}
		if _, exists := cells[lookup]; exists {
			t.Fatalf("duplicate staleness cell %+v", lookup)
		}
		cells[lookup] = row
		validateStalenessRow(t, row, index)
	}

	// H1: zero-noise fresh and boundary cases follow the memory predicate
	// exactly in both the measured and opt-in declared blocks.
	h1Checked := 0
	for _, row := range rows {
		if row[index["noise_sigma_mib"]] != "0" {
			continue
		}
		ageCase := row[index["age_case"]]
		if ageCase != "fresh" && ageCase != "boundary" {
			continue
		}
		h1Checked++
		if parseInteger(t, row, index, "false_admit") != 0 ||
			parseInteger(t, row, index, "false_reject") != 0 ||
			parseInteger(t, row, index, "margin_band_reject") != parseInteger(t, row, index, "margin_band") ||
			parseInteger(t, row, index, "true_shortfall_reject") != parseInteger(t, row, index, "unsafe") ||
			parseInteger(t, row, index, "accepted") != parseInteger(t, row, index, "safe") {
			t.Fatalf("H1 failed at %v", row)
		}
	}
	if h1Checked != 288 {
		t.Fatalf("H1 checked rows = %d, want 288", h1Checked)
	}

	// H2: stale-required rows never admit, and every stale-required row is
	// fully stale (all trials).
	staleRows := 0
	totalStaleTrials := 0
	totalStaleAccept := 0
	for _, row := range rows {
		staleTrials := parseInteger(t, row, index, "stale_trials")
		trials := parseInteger(t, row, index, "trials")
		staleAccept := parseInteger(t, row, index, "stale_accept")
		totalStaleTrials += staleTrials
		totalStaleAccept += staleAccept
		if staleTrials == 0 {
			continue
		}
		staleRows++
		if staleTrials != trials {
			t.Fatalf("partially stale row: %v", row)
		}
		if staleAccept != 0 || parseInteger(t, row, index, "accepted") != 0 {
			t.Fatalf("H2 failed: stale row admitted: %v", row)
		}
	}
	if staleRows != 832 || totalStaleTrials != 8_320_000 || totalStaleAccept != 0 {
		t.Fatalf("H2 totals = rows %d stale_trials %d stale_accept %d", staleRows, totalStaleTrials, totalStaleAccept)
	}

	// H3: with the age check off (MaxAgeMillis=0), the expired age sample is
	// accepted exactly like the fresh sample; old_sample_accept is reported
	// rather than hidden.
	offExpiredRows := 0
	minimumAccepted, maximumAccepted := math.MaxInt, 0
	for _, row := range rows {
		if row[index["check_mode"]] != checkModeMeasured ||
			row[index["max_age_millis"]] != "0" ||
			row[index["age_case"]] != "expired" {
			continue
		}
		offExpiredRows++
		accepted := parseInteger(t, row, index, "accepted")
		oldSampleAccept := parseInteger(t, row, index, "old_sample_accept")
		if accepted <= 0 || oldSampleAccept != accepted {
			t.Fatalf("H3 failed at %v", row)
		}
		if accepted < minimumAccepted {
			minimumAccepted = accepted
		}
		if accepted > maximumAccepted {
			maximumAccepted = accepted
		}
		fresh := stalenessLookup{
			checkMode:     checkModeMeasured,
			noiseSigmaMiB: parseInteger(t, row, index, "noise_sigma_mib"),
			maxAgeMillis:  0,
			ageCase:       "fresh",
			gapPercent:    parseInteger(t, row, index, "gap_percent"),
			marginMiB:     parseInteger(t, row, index, "margin_mib"),
		}
		if parseInteger(t, cells[fresh], index, "accepted") != accepted {
			t.Fatalf("H3 failed: off expired accepted differs from off fresh at %v", fresh)
		}
	}
	if offExpiredRows != 32 || minimumAccepted != 4_048 || maximumAccepted != 4_754 {
		t.Fatalf("H3 rows/min/max = %d/%d/%d, want 32/4048/4754", offExpiredRows, minimumAccepted, maximumAccepted)
	}

	// H4: accepted is non-increasing with margin on every axis.
	marginAxes := make(map[[6]string]map[int]int)
	for _, row := range rows {
		key := [6]string{
			row[index["check_mode"]], row[index["noise_sigma_mib"]],
			row[index["max_age_millis"]], row[index["declared_max_age_millis"]],
			row[index["age_case"]], row[index["gap_percent"]],
		}
		byMargin := marginAxes[key]
		if byMargin == nil {
			byMargin = make(map[int]int)
			marginAxes[key] = byMargin
		}
		byMargin[parseInteger(t, row, index, "margin_mib")] = parseInteger(t, row, index, "accepted")
	}
	monotonicityViolations := 0
	for key, byMargin := range marginAxes {
		previous := math.MaxInt
		for _, margin := range []int{0, 64, 128, 256} {
			accepted, ok := byMargin[margin]
			if !ok {
				t.Fatalf("H4 axis %v missing margin %d", key, margin)
			}
			if accepted > previous {
				monotonicityViolations++
			}
			previous = accepted
		}
	}
	if len(marginAxes) != 360 || monotonicityViolations != 0 {
		t.Fatalf("H4 axes/violations = %d/%d, want 360/0", len(marginAxes), monotonicityViolations)
	}

	// H5: all gate decision counts are identical across gap levels; the gate
	// reads the measured channel only.
	gapAxes := make(map[[6]string]map[int][]string)
	for _, row := range rows {
		key := [6]string{
			row[index["check_mode"]], row[index["noise_sigma_mib"]],
			row[index["max_age_millis"]], row[index["declared_max_age_millis"]],
			row[index["age_case"]], row[index["margin_mib"]],
		}
		byGap := gapAxes[key]
		if byGap == nil {
			byGap = make(map[int][]string)
			gapAxes[key] = byGap
		}
		counts := make([]string, 0, len(stalenessCountColumns))
		for _, column := range stalenessCountColumns {
			counts = append(counts, row[index[column]])
		}
		byGap[parseInteger(t, row, index, "gap_percent")] = counts
	}
	gapMismatches := 0
	for key, byGap := range gapAxes {
		reference := byGap[0]
		if reference == nil {
			t.Fatalf("H5 axis %v missing gap 0", key)
		}
		for _, gapPercent := range []int{0, 5, 10, 20} {
			counts := byGap[gapPercent]
			if counts == nil {
				t.Fatalf("H5 axis %v missing gap %d", key, gapPercent)
			}
			for position := range counts {
				if counts[position] != reference[position] {
					gapMismatches++
					break
				}
			}
		}
	}
	if len(gapAxes) != 360 || gapMismatches != 0 {
		t.Fatalf("H5 groups/mismatches = %d/%d, want 360/0", len(gapAxes), gapMismatches)
	}

	// H6: opt-in declared freshness accepts fresh and boundary declared samples
	// exactly like the default gate, and rejects expired/future/missing
	// declared samples with declared_stale across all trials.
	declaredChecked := 0
	declaredFreshBoundary := 0
	declaredStale := 0
	for _, row := range rows {
		if row[index["check_mode"]] != checkModeDeclaredOptIn {
			continue
		}
		declaredChecked++
		ageCase := row[index["age_case"]]
		if ageCase == "fresh" || ageCase == "boundary" {
			declaredFreshBoundary++
			measuredFresh := stalenessLookup{
				checkMode:     checkModeMeasured,
				noiseSigmaMiB: parseInteger(t, row, index, "noise_sigma_mib"),
				maxAgeMillis:  10_000,
				ageCase:       "fresh",
				gapPercent:    parseInteger(t, row, index, "gap_percent"),
				marginMiB:     parseInteger(t, row, index, "margin_mib"),
			}
			reference := cells[measuredFresh]
			if reference == nil {
				t.Fatalf("missing measured fresh reference for %v", measuredFresh)
			}
			for _, column := range stalenessCountColumns {
				if row[index[column]] != reference[index[column]] {
					t.Fatalf("H6 fresh/boundary mismatch on %s at %v", column, row)
				}
			}
			if parseInteger(t, row, index, "declared_stale_rejects") != 0 {
				t.Fatalf("H6 fresh/boundary declared_stale rejects at %v", row)
			}
			continue
		}
		declaredStale++
		if parseInteger(t, row, index, "accepted") != 0 ||
			parseInteger(t, row, index, "stale_accept") != 0 ||
			parseInteger(t, row, index, "stale_trials") != parseInteger(t, row, index, "trials") ||
			parseInteger(t, row, index, "declared_stale_rejects") != parseInteger(t, row, index, "trials") ||
			parseInteger(t, row, index, "measured_shortfall_rejects") != 0 {
			t.Fatalf("H6 stale declared row admitted or wrong reason: %v", row)
		}
	}
	if declaredChecked != 640 || declaredFreshBoundary != 256 || declaredStale != 384 {
		t.Fatalf("H6 checked/fresh/stale = %d/%d/%d, want 640/256/384", declaredChecked, declaredFreshBoundary, declaredStale)
	}

	// Boundary timestamps accept exactly like fresh timestamps at every
	// threshold (the age <= threshold check includes equality).
	boundaryMismatches := 0
	for lookup, row := range cells {
		if lookup.ageCase != "boundary" {
			continue
		}
		freshLookup := lookup
		freshLookup.ageCase = "fresh"
		freshRow := cells[freshLookup]
		if freshRow == nil {
			t.Fatalf("missing fresh counterpart for %+v", lookup)
		}
		for _, column := range stalenessCountColumns {
			if row[index[column]] != freshRow[index[column]] {
				boundaryMismatches++
				break
			}
		}
	}
	if boundaryMismatches != 0 {
		t.Fatalf("boundary/fresh mismatches = %d, want 0", boundaryMismatches)
	}

	// Total decisions and pinned exact cells.
	if totalTrials := len(rows) * 10_000; totalTrials != 14_400_000 {
		t.Fatalf("total trials = %d, want 14400000", totalTrials)
	}
	assertStalenessCell(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 0, maxAgeMillis: 10_000,
		ageCase: "fresh", gapPercent: 10, marginMiB: 128,
	}, map[string]int{
		"unsafe": 5_246, "margin_band": 314, "safe": 4_440,
		"false_admit": 0, "margin_band_reject": 314, "margin_band_accept": 0,
		"true_shortfall_reject": 5_246, "false_reject": 0,
		"stale_trials": 0, "stale_accept": 0, "old_sample_accept": 0,
		"stale_telemetry_rejects": 0, "declared_stale_rejects": 0,
		"measured_shortfall_rejects": 5_560, "accepted": 4_440,
	})
	assertStalenessCell(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 64, maxAgeMillis: 0,
		ageCase: "fresh", gapPercent: 0, marginMiB: 0,
	}, map[string]int{
		"unsafe": 5_387, "margin_band": 0, "safe": 4_613,
		"false_admit": 72, "margin_band_reject": 0, "margin_band_accept": 0,
		"true_shortfall_reject": 5_315, "false_reject": 47,
		"stale_trials": 0, "stale_accept": 0, "old_sample_accept": 0,
		"stale_telemetry_rejects": 0, "declared_stale_rejects": 0,
		"measured_shortfall_rejects": 5_362, "accepted": 4_638,
	})
	assertStalenessCell(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 64, maxAgeMillis: 10_000,
		ageCase: "fresh", gapPercent: 10, marginMiB: 128,
	}, map[string]int{
		"unsafe": 5_387, "margin_band": 285, "safe": 4_328,
		"false_admit": 0, "margin_band_reject": 227, "margin_band_accept": 58,
		"true_shortfall_reject": 5_387, "false_reject": 63,
		"stale_trials": 0, "stale_accept": 0, "old_sample_accept": 0,
		"stale_telemetry_rejects": 0, "declared_stale_rejects": 0,
		"measured_shortfall_rejects": 5_677, "accepted": 4_323,
	})
	assertStalenessCell(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 64, maxAgeMillis: 10_000,
		ageCase: "expired", gapPercent: 10, marginMiB: 128,
	}, map[string]int{
		"unsafe": 5_387, "margin_band": 285, "safe": 4_328,
		"false_admit": 0, "margin_band_reject": 285, "margin_band_accept": 0,
		"true_shortfall_reject": 5_387, "false_reject": 4_328,
		"stale_trials": 10_000, "stale_accept": 0, "old_sample_accept": 0,
		"stale_telemetry_rejects": 10_000, "declared_stale_rejects": 0,
		"measured_shortfall_rejects": 0, "accepted": 0,
	})
	assertStalenessCell(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 64, maxAgeMillis: 0,
		ageCase: "expired", gapPercent: 10, marginMiB: 128,
	}, map[string]int{
		"unsafe": 5_387, "margin_band": 285, "safe": 4_328,
		"false_admit": 0, "margin_band_reject": 227, "margin_band_accept": 58,
		"true_shortfall_reject": 5_387, "false_reject": 63,
		"stale_trials": 0, "stale_accept": 0, "old_sample_accept": 4_323,
		"stale_telemetry_rejects": 0, "declared_stale_rejects": 0,
		"measured_shortfall_rejects": 5_677, "accepted": 4_323,
	})
	assertStalenessCell(t, cells, index, stalenessLookup{
		checkMode: checkModeDeclaredOptIn, noiseSigmaMiB: 64, maxAgeMillis: 10_000,
		declaredMaxAgeMillis: 10_000, ageCase: "fresh", gapPercent: 10, marginMiB: 128,
	}, map[string]int{
		"unsafe": 5_387, "margin_band": 285, "safe": 4_328,
		"false_admit": 0, "margin_band_reject": 227, "margin_band_accept": 58,
		"true_shortfall_reject": 5_387, "false_reject": 63,
		"stale_trials": 0, "stale_accept": 0, "old_sample_accept": 0,
		"stale_telemetry_rejects": 0, "declared_stale_rejects": 0,
		"measured_shortfall_rejects": 5_677, "accepted": 4_323,
	})
	assertStalenessCell(t, cells, index, stalenessLookup{
		checkMode: checkModeDeclaredOptIn, noiseSigmaMiB: 64, maxAgeMillis: 10_000,
		declaredMaxAgeMillis: 10_000, ageCase: "expired", gapPercent: 10, marginMiB: 128,
	}, map[string]int{
		"unsafe": 5_387, "margin_band": 285, "safe": 4_328,
		"false_admit": 0, "margin_band_reject": 285, "margin_band_accept": 0,
		"true_shortfall_reject": 5_387, "false_reject": 4_328,
		"stale_trials": 10_000, "stale_accept": 0, "old_sample_accept": 0,
		"stale_telemetry_rejects": 0, "declared_stale_rejects": 10_000,
		"measured_shortfall_rejects": 0, "accepted": 0,
	})
	assertStalenessRate(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 64, maxAgeMillis: 0,
		ageCase: "fresh", gapPercent: 0, marginMiB: 0,
	}, "false_admit_rate", "0.013366")
	assertStalenessRate(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 64, maxAgeMillis: 10_000,
		ageCase: "fresh", gapPercent: 10, marginMiB: 128,
	}, "accept_rate", "0.432300")
	assertStalenessRate(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 64, maxAgeMillis: 10_000,
		ageCase: "fresh", gapPercent: 10, marginMiB: 128,
	}, "margin_band_reject_rate", "0.796491")
	assertStalenessRate(t, cells, index, stalenessLookup{
		checkMode: checkModeMeasured, noiseSigmaMiB: 0, maxAgeMillis: 0,
		ageCase: "fresh", gapPercent: 0, marginMiB: 0,
	}, "margin_band_reject_rate", "")
}

func validateStalenessRow(t *testing.T, row []string, index map[string]int) {
	t.Helper()
	if parseInteger(t, row, index, "seeds") != 20 || parseInteger(t, row, index, "trials") != 10_000 {
		t.Fatalf("seeds/trials = %v", row)
	}
	unsafe := parseInteger(t, row, index, "unsafe")
	marginBand := parseInteger(t, row, index, "margin_band")
	safe := parseInteger(t, row, index, "safe")
	trials := parseInteger(t, row, index, "trials")
	if unsafe+marginBand+safe != trials {
		t.Fatalf("regions do not sum to trials: %v", row)
	}
	falseAdmit := parseInteger(t, row, index, "false_admit")
	trueShortfallReject := parseInteger(t, row, index, "true_shortfall_reject")
	if falseAdmit+trueShortfallReject != unsafe {
		t.Fatalf("unsafe split does not sum: %v", row)
	}
	marginBandReject := parseInteger(t, row, index, "margin_band_reject")
	marginBandAccept := parseInteger(t, row, index, "margin_band_accept")
	if marginBandReject+marginBandAccept != marginBand {
		t.Fatalf("margin band split does not sum: %v", row)
	}
	accepted := parseInteger(t, row, index, "accepted")
	falseReject := parseInteger(t, row, index, "false_reject")
	if accepted != falseAdmit+marginBandAccept+safe-falseReject {
		t.Fatalf("accepted identity failed: %v", row)
	}
	reasons := parseInteger(t, row, index, "stale_telemetry_rejects") +
		parseInteger(t, row, index, "declared_stale_rejects") +
		parseInteger(t, row, index, "measured_shortfall_rejects")
	if reasons != trials-accepted {
		t.Fatalf("reject reason sum failed: %v", row)
	}
	staleTrials := parseInteger(t, row, index, "stale_trials")
	if staleTrials != 0 && staleTrials != trials {
		t.Fatalf("stale_trials = %d, want 0 or %d", staleTrials, trials)
	}
	if parseInteger(t, row, index, "stale_accept") > staleTrials {
		t.Fatalf("stale_accept > stale_trials: %v", row)
	}
	if parseInteger(t, row, index, "old_sample_accept") > accepted {
		t.Fatalf("old_sample_accept > accepted: %v", row)
	}
	rateChecks := map[string][2]int{
		"false_admit_rate":           {falseAdmit, unsafe},
		"margin_band_reject_rate":    {marginBandReject, marginBand},
		"margin_band_accept_rate":    {marginBandAccept, marginBand},
		"true_shortfall_reject_rate": {trueShortfallReject, unsafe},
		"false_reject_rate":          {falseReject, safe},
		"stale_accept_rate":          {parseInteger(t, row, index, "stale_accept"), staleTrials},
		"accept_rate":                {accepted, trials},
	}
	for column, values := range rateChecks {
		want := formatRate(values[0], values[1])
		if got := row[index[column]]; got != want {
			t.Fatalf("%s = %q, want %q: %v", column, got, want, row)
		}
	}
}

func assertStalenessCell(
	t *testing.T,
	cells map[stalenessLookup][]string,
	index map[string]int,
	lookup stalenessLookup,
	expected map[string]int,
) {
	t.Helper()
	row := cells[lookup]
	if row == nil {
		t.Fatalf("missing staleness cell %+v", lookup)
	}
	for column, want := range expected {
		if got := parseInteger(t, row, index, column); got != want {
			t.Fatalf("cell %+v %s = %d, want %d", lookup, column, got, want)
		}
	}
}

func assertStalenessRate(
	t *testing.T,
	cells map[stalenessLookup][]string,
	index map[string]int,
	lookup stalenessLookup,
	column string,
	want string,
) {
	t.Helper()
	row := cells[lookup]
	if row == nil {
		t.Fatalf("missing staleness cell %+v", lookup)
	}
	if got := row[index[column]]; got != want {
		t.Fatalf("cell %+v %s = %q, want %q", lookup, column, got, want)
	}
}

func checkWeightFrozenCriteria(t *testing.T) {
	t.Helper()
	header, rows := readCSVFile(t, weightCSVPath)
	checkHeader(t, header, weightHeader)
	if len(rows) != 540 {
		t.Fatalf("weight data rows = %d, want 540", len(rows))
	}
	index := headerIndex(t, header)
	expectedWeights := map[string][3]float64{
		"base":               {1, 1, 0},
		"interference_only":  {1, 0, 0},
		"gap_only":           {0, 1, 0},
		"packing_only":       {0, 0, 1},
		"balanced":           {1, 1, 0.5},
		"interference_heavy": {2, 1, 0.5},
		"gap_zero":           {1, 0, 0.5},
		"gap_two":            {1, 2, 0.5},
		"packing_heavy":      {1, 1, 2},
	}
	expectedPods := map[string]int{"light": 500, "medium": 1_000, "tight": 1_000}
	cells := make(map[weightLookup][]string, len(rows))
	loadCounts := make(map[string]int)
	startupFailures := 0
	for _, row := range rows {
		lookup := weightLookup{
			load:      row[index["load"]],
			seed:      parseInteger(t, row, index, "seed"),
			weightSet: row[index["weight_set"]],
		}
		if _, exists := cells[lookup]; exists {
			t.Fatalf("duplicate weight cell %+v", lookup)
		}
		cells[lookup] = row
		loadCounts[lookup.load]++
		if lookup.seed < 1 || lookup.seed > 20 {
			t.Fatalf("bad seed in weight cell %+v", lookup)
		}
		weights, ok := expectedWeights[lookup.weightSet]
		if !ok {
			t.Fatalf("unknown weight set %q", lookup.weightSet)
		}
		for position, column := range []string{"interference_weight", "gap_weight", "packing_weight"} {
			if got := parseFloat(t, row, index, column); got != weights[position] {
				t.Fatalf("%s %s = %v, want %v", lookup.weightSet, column, got, weights[position])
			}
		}
		started := parseInteger(t, row, index, "started")
		completed := parseInteger(t, row, index, "completed")
		failures := parseInteger(t, row, index, "startup_failures")
		startupFailures += failures
		wantPods := expectedPods[lookup.load]
		if started != wantPods || completed != wantPods {
			t.Fatalf("H9 failed at %+v: started/completed = %d/%d, want %d", lookup, started, completed, wantPods)
		}
	}
	if len(loadCounts) != 3 || loadCounts["light"] != 180 || loadCounts["medium"] != 180 || loadCounts["tight"] != 180 {
		t.Fatalf("load row counts = %v", loadCounts)
	}
	if startupFailures != 0 {
		t.Fatalf("H8 failed: total startup failures = %d", startupFailures)
	}
	for _, load := range []string{"light", "medium", "tight"} {
		for seed := 1; seed <= 20; seed++ {
			for weightSet := range expectedWeights {
				if cells[weightLookup{load: load, seed: seed, weightSet: weightSet}] == nil {
					t.Fatalf("missing weight cell %s/%d/%s", load, seed, weightSet)
				}
			}
		}
	}

	// H10: at least one non-base weight set changes a placement metric on at
	// least one load/seed.
	nonBaseRows := 0
	changedRows := 0
	changedSets := make(map[string]bool)
	for _, row := range rows {
		weightSet := row[index["weight_set"]]
		if weightSet == "base" {
			continue
		}
		nonBaseRows++
		baseRow := cells[weightLookup{
			load:      row[index["load"]],
			seed:      parseInteger(t, row, index, "seed"),
			weightSet: "base",
		}]
		changed := false
		for _, column := range weightMetricColumns {
			if row[index[column]] != baseRow[index[column]] {
				changed = true
				break
			}
		}
		if changed {
			changedRows++
			changedSets[weightSet] = true
		}
	}
	if nonBaseRows != 480 || changedRows != 401 {
		t.Fatalf("H10 non-base/changed rows = %d/%d, want 480/401", nonBaseRows, changedRows)
	}
	if len(changedSets) != 7 {
		t.Fatalf("H10 changed weight sets = %v, want 7 sets", changedSets)
	}
	for _, weightSet := range []string{"balanced", "gap_only", "gap_two", "gap_zero", "interference_heavy", "packing_heavy", "packing_only"} {
		if !changedSets[weightSet] {
			t.Fatalf("H10 expected %s to change a metric", weightSet)
		}
	}
	if changedSets["interference_only"] {
		t.Fatal("H10 unexpected change for interference_only")
	}

	// H11: gap weight changes no outcome on this trace; gap_zero, balanced,
	// and gap_two are identical, and base equals interference_only.
	gapTripleMismatches := 0
	baseMismatches := 0
	for _, load := range []string{"light", "medium", "tight"} {
		for seed := 1; seed <= 20; seed++ {
			balanced := cells[weightLookup{load: load, seed: seed, weightSet: "balanced"}]
			for _, weightSet := range []string{"gap_zero", "gap_two"} {
				other := cells[weightLookup{load: load, seed: seed, weightSet: weightSet}]
				for _, column := range weightMetricColumns {
					if other[index[column]] != balanced[index[column]] {
						gapTripleMismatches++
					}
				}
			}
			base := cells[weightLookup{load: load, seed: seed, weightSet: "base"}]
			interferenceOnly := cells[weightLookup{load: load, seed: seed, weightSet: "interference_only"}]
			for _, column := range weightMetricColumns {
				if base[index[column]] != interferenceOnly[index[column]] {
					baseMismatches++
				}
			}
		}
	}
	if gapTripleMismatches != 0 || baseMismatches != 0 {
		t.Fatalf("H11 mismatches gap_triple=%d base=%d, want 0/0", gapTripleMismatches, baseMismatches)
	}

	// Paired direction counts against base for tight-load deadline misses
	// (lower is better).
	expectedDirections := map[string][3]int{
		"interference_only":  {0, 20, 0},
		"gap_only":           {7, 3, 10},
		"packing_only":       {2, 4, 14},
		"balanced":           {7, 4, 9},
		"interference_heavy": {6, 4, 10},
		"gap_zero":           {7, 4, 9},
		"gap_two":            {7, 4, 9},
		"packing_heavy":      {7, 2, 11},
	}
	for weightSet, want := range expectedDirections {
		better, ties, worse := 0, 0, 0
		for seed := 1; seed <= 20; seed++ {
			baseMisses := parseInteger(t, cells[weightLookup{load: "tight", seed: seed, weightSet: "base"}], index, "deadline_misses")
			armMisses := parseInteger(t, cells[weightLookup{load: "tight", seed: seed, weightSet: weightSet}], index, "deadline_misses")
			switch {
			case armMisses < baseMisses:
				better++
			case armMisses == baseMisses:
				ties++
			default:
				worse++
			}
		}
		if better != want[0] || ties != want[1] || worse != want[2] {
			t.Fatalf("tight %s paired direction = %d/%d/%d, want %d/%d/%d",
				weightSet, better, ties, worse, want[0], want[1], want[2])
		}
	}

	// Pinned raw rows.
	assertWeightCell(t, cells, index, weightLookup{load: "light", seed: 1, weightSet: "base"}, map[string]string{
		"started": "500", "startup_failures": "0", "completed": "500", "deadline_misses": "0",
		"jct_p50_ticks": "6.000000", "jct_p95_ticks": "10.000000",
		"slice_fill_peak_pct": "24.687500", "mem_fill_peak_pct": "28.125000",
		"cards_used_peak": "43", "pods_per_card_peak": "4.545455",
	})
	for _, expected := range []struct {
		weightSet string
		misses    int
	}{
		{"base", 55},
		{"interference_only", 55},
		{"gap_only", 54},
		{"packing_only", 56},
		{"balanced", 54},
		{"interference_heavy", 53},
		{"gap_zero", 54},
		{"gap_two", 54},
		{"packing_heavy", 53},
	} {
		assertWeightCell(t, cells, index, weightLookup{load: "tight", seed: 1, weightSet: expected.weightSet}, map[string]string{
			"deadline_misses": strconv.Itoa(expected.misses),
		})
	}

	// Pinned means for the key cells (fully recomputed from the CSV).
	assertWeightMean(t, cells, index, weightLookup{load: "light", weightSet: "base"}, "deadline_misses", 0)
	assertWeightMean(t, cells, index, weightLookup{load: "medium", weightSet: "base"}, "slice_fill_peak_pct", 83.234375)
	assertWeightMean(t, cells, index, weightLookup{load: "medium", weightSet: "base"}, "mem_fill_peak_pct", 93.7421875)
	assertWeightMean(t, cells, index, weightLookup{load: "medium", weightSet: "balanced"}, "slice_fill_peak_pct", 82.765625)
	assertWeightMean(t, cells, index, weightLookup{load: "medium", weightSet: "balanced"}, "mem_fill_peak_pct", 93.75)
	assertWeightMean(t, cells, index, weightLookup{load: "medium", weightSet: "balanced"}, "jct_p50_ticks", 7.35)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "base"}, "deadline_misses", 64.55)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "base"}, "slice_fill_peak_pct", 85.90625)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "base"}, "mem_fill_peak_pct", 93.75)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "interference_only"}, "deadline_misses", 64.55)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "gap_only"}, "deadline_misses", 65.85)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "packing_only"}, "deadline_misses", 66.75)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "balanced"}, "deadline_misses", 65.05)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "balanced"}, "slice_fill_peak_pct", 86.375)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "interference_heavy"}, "deadline_misses", 65.4)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "gap_zero"}, "deadline_misses", 65.05)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "gap_two"}, "deadline_misses", 65.05)
	assertWeightMean(t, cells, index, weightLookup{load: "tight", weightSet: "packing_heavy"}, "deadline_misses", 66.1)

	maximumMisses := 0
	for _, row := range rows {
		if misses := parseInteger(t, row, index, "deadline_misses"); misses > maximumMisses {
			maximumMisses = misses
		}
	}
	if maximumMisses != 106 {
		t.Fatalf("maximum deadline misses = %d, want 106", maximumMisses)
	}
	checkComparisonMatrixParity(t, cells, index)
}

// checkComparisonMatrixParity verifies V1 against the frozen comparison-matrix
// means within the raw CSV rounding tolerance.
func checkComparisonMatrixParity(t *testing.T, cells map[weightLookup][]string, index map[string]int) {
	t.Helper()
	comparisonHeader, comparisonRows := readCSVFile(t, "../comparison-matrix/data/comparison-matrix.csv")
	comparisonIndex := headerIndex(t, comparisonHeader)
	pairs := []struct {
		load      string
		arm       string
		weightSet string
	}{
		{"medium", "gate_scored", "base"},
		{"medium", "gate_scored_packing", "balanced"},
		{"tight", "gate_scored", "base"},
		{"tight", "gate_scored_packing", "balanced"},
	}
	for _, pair := range pairs {
		for _, column := range []string{"deadline_misses", "jct_p50_ticks", "slice_fill_peak_pct", "mem_fill_peak_pct"} {
			sum := 0.0
			count := 0
			for _, row := range comparisonRows {
				if row[comparisonIndex["load"]] == pair.load && row[comparisonIndex["arm"]] == pair.arm {
					sum += parseFloat(t, row, comparisonIndex, column)
					count++
				}
			}
			if count != 20 {
				t.Fatalf("comparison-matrix %s/%s has %d rows, want 20", pair.load, pair.arm, count)
			}
			comparisonMean := sum / float64(count)
			var newSum float64
			for seed := 1; seed <= 20; seed++ {
				row := cells[weightLookup{load: pair.load, seed: seed, weightSet: pair.weightSet}]
				if row == nil {
					t.Fatalf("missing weight cell %s/%d/%s", pair.load, seed, pair.weightSet)
				}
				newSum += parseFloat(t, row, index, column)
			}
			newMean := newSum / 20
			if math.Abs(comparisonMean-newMean) > 0.002 {
				t.Fatalf("V1 failed: %s/%s/%s = %.6f, comparison-matrix %.6f", pair.load, pair.weightSet, column, newMean, comparisonMean)
			}
		}
	}
}

func assertWeightCell(
	t *testing.T,
	cells map[weightLookup][]string,
	index map[string]int,
	lookup weightLookup,
	expected map[string]string,
) {
	t.Helper()
	row := cells[lookup]
	if row == nil {
		t.Fatalf("missing weight cell %+v", lookup)
	}
	for column, want := range expected {
		if got := row[index[column]]; got != want {
			t.Fatalf("weight cell %+v %s = %q, want %q", lookup, column, got, want)
		}
	}
}

func assertWeightMean(
	t *testing.T,
	cells map[weightLookup][]string,
	index map[string]int,
	lookup weightLookup,
	column string,
	want float64,
) {
	t.Helper()
	sum := 0.0
	count := 0
	for seed := 1; seed <= 20; seed++ {
		row := cells[weightLookup{load: lookup.load, seed: seed, weightSet: lookup.weightSet}]
		if row == nil {
			t.Fatalf("missing weight cell %s/%d/%s", lookup.load, seed, lookup.weightSet)
		}
		sum += parseFloat(t, row, index, column)
		count++
	}
	if got := sum / float64(count); math.Abs(got-want) > 1e-9 {
		t.Fatalf("mean %s/%s %s = %.9f, want %.9f", lookup.load, lookup.weightSet, column, got, want)
	}
}

// TestRepeatArtifactsMatch pins byte-identical repeats of both CSVs.
func TestRepeatArtifactsMatch(t *testing.T) {
	for _, pair := range []struct {
		base       string
		repeat     string
		wantSHA256 string
	}{
		{stalenessCSVPath, stalenessRepeatCSVPath, stalenessCSVSHA256},
		{weightCSVPath, weightRepeatCSVPath, weightCSVSHA256},
	} {
		base := readFile(t, pair.base)
		repeat := readFile(t, pair.repeat)
		if !bytes.Equal(base, repeat) {
			t.Fatalf("repeat mismatch: %s and %s differ", pair.base, pair.repeat)
		}
		for _, file := range []struct {
			path string
			data []byte
		}{{pair.base, base}, {pair.repeat, repeat}} {
			sum := sha256.Sum256(file.data)
			if got := hex.EncodeToString(sum[:]); got != pair.wantSHA256 {
				t.Fatalf("%s SHA-256 = %s, want %s", file.path, got, pair.wantSHA256)
			}
		}
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	sum := sha256.Sum256(readFile(t, path))
	return hex.EncodeToString(sum[:])
}

func readCSVFile(t *testing.T, path string) ([]string, [][]string) {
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
		t.Fatalf("%s has no header", path)
	}
	return records[0], records[1:]
}

func checkHeader(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("header = %v, want %v", got, want)
	}
	for position := range want {
		if got[position] != want[position] {
			t.Fatalf("header[%d] = %q, want %q", position, got[position], want[position])
		}
	}
}

func headerIndex(t *testing.T, header []string) map[string]int {
	t.Helper()
	index := make(map[string]int, len(header))
	for position, name := range header {
		index[name] = position
	}
	return index
}

func parseInteger(t *testing.T, row []string, index map[string]int, column string) int {
	t.Helper()
	position, ok := index[column]
	if !ok {
		t.Fatalf("unknown column %q", column)
	}
	value, err := strconv.Atoi(row[position])
	if err != nil {
		t.Fatalf("column %s = %q: %v", column, row[position], err)
	}
	return value
}

func parseFloat(t *testing.T, row []string, index map[string]int, column string) float64 {
	t.Helper()
	position, ok := index[column]
	if !ok {
		t.Fatalf("unknown column %q", column)
	}
	value, err := strconv.ParseFloat(row[position], 64)
	if err != nil {
		t.Fatalf("column %s = %q: %v", column, row[position], err)
	}
	return value
}
