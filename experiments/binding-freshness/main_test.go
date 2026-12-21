package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

const (
	bindingCSVPath       = "data/binding-freshness.csv"
	bindingRepeatCSVPath = "data/binding-freshness-repeat.csv"
	bindingCSVSHA256     = "8e7e53b530829a88149802e8c836c4c6a4c70744565950167bea8d7a0a23a966"
	bindingDataRows      = 209
)

type activationLookup struct {
	load         string
	scenario     string
	maxAgeMillis int
	arm          string
}

type configLookup struct {
	domain   string
	scenario string
}

type hiddenLookup struct {
	load     string
	scenario string
}

type parsedRow struct {
	values map[string]string
	raw    []string
}

func TestFrozenArtifactAndGrid(t *testing.T) {
	if got := fileSHA256(t, bindingCSVPath); got != bindingCSVSHA256 {
		t.Fatalf("%s SHA-256 = %s; rerun the experiment before editing the test", bindingCSVPath, got)
	}
	header, rawRows := readCSVFile(t, bindingCSVPath)
	checkHeader(t, header, bindingHeader)
	if len(rawRows) != bindingDataRows {
		t.Fatalf("data rows = %d, want %d", len(rawRows), bindingDataRows)
	}
	index := headerIndex(t, header)
	rows := make([]parsedRow, 0, len(rawRows))
	for _, raw := range rawRows {
		if len(raw) != len(bindingHeader) {
			t.Fatalf("row has %d columns, want %d: %v", len(raw), len(bindingHeader), raw)
		}
		values := make(map[string]string, len(bindingHeader))
		for position, name := range bindingHeader {
			values[name] = raw[position]
		}
		rows = append(rows, parsedRow{values: values, raw: raw})
	}

	activationRows := make(map[activationLookup]parsedRow, 180)
	configRows := make(map[configLookup]parsedRow, 17)
	hiddenRows := make(map[hiddenLookup]parsedRow, 12)
	for _, row := range rows {
		switch row.values["part"] {
		case "activation":
			key := activationLookup{
				load:         row.values["load"],
				scenario:     row.values["scenario"],
				maxAgeMillis: parseRowInteger(t, row, "max_age_millis"),
				arm:          row.values["arm"],
			}
			if _, exists := activationRows[key]; exists {
				t.Fatalf("duplicate activation key %+v", key)
			}
			activationRows[key] = row
			validateActivationRow(t, row, key)
		case "config":
			key := configLookup{domain: row.values["load"], scenario: row.values["scenario"]}
			if _, exists := configRows[key]; exists {
				t.Fatalf("duplicate config key %+v", key)
			}
			configRows[key] = row
			validateConfigRow(t, row)
		case "hidden_slice":
			key := hiddenLookup{load: row.values["load"], scenario: row.values["scenario"]}
			if _, exists := hiddenRows[key]; exists {
				t.Fatalf("duplicate hidden-slice key %+v", key)
			}
			hiddenRows[key] = row
			validateHiddenRow(t, row)
		default:
			t.Fatalf("unknown part %q", row.values["part"])
		}
	}
	if len(activationRows) != 180 {
		t.Fatalf("activation rows = %d, want 180", len(activationRows))
	}
	if len(configRows) != 17 {
		t.Fatalf("config rows = %d, want 17", len(configRows))
	}
	if len(hiddenRows) != 12 {
		t.Fatalf("hidden-slice rows = %d, want 12", len(hiddenRows))
	}

	for _, load := range []string{"light", "medium", "tight"} {
		for _, scenario := range []string{
			"fresh", "boundary", "expired", "future", "missing",
			"declared_stale", "declared_missing", "measured_shortfall",
			"infeasible_slices", "infeasible_memory",
		} {
			for _, maxAge := range []int{1000, 5000, 10000} {
				for _, arm := range []string{"legacy", "gated"} {
					key := activationLookup{load: load, scenario: scenario, maxAgeMillis: maxAge, arm: arm}
					if _, exists := activationRows[key]; !exists {
						t.Fatalf("missing activation cell %+v", key)
					}
				}
			}
		}
	}

	expectedConfig := map[configLookup]struct {
		rejected   int
		accepted   int
		statusCode int
	}{
		{domain: "config", scenario: "require_freshness_zero_max_age"}:                   {rejected: 1, accepted: 0, statusCode: 0},
		{domain: "config", scenario: "require_freshness_zero_max_age_allow_no_max_age"}:  {rejected: 0, accepted: 1, statusCode: 0},
		{domain: "config", scenario: "require_freshness_positive_max_age"}:               {rejected: 0, accepted: 1, statusCode: 0},
		{domain: "config", scenario: "negative_declared_max_age"}:                        {rejected: 1, accepted: 0, statusCode: 0},
		{domain: "config", scenario: "negative_max_age"}:                                 {rejected: 1, accepted: 0, statusCode: 0},
		{domain: "handler", scenario: "require_freshness_zero_max_age"}:                  {rejected: 1, accepted: 0, statusCode: 0},
		{domain: "handler", scenario: "require_freshness_zero_max_age_allow_no_max_age"}: {rejected: 0, accepted: 1, statusCode: 0},
		{domain: "handler", scenario: "require_freshness_positive_max_age"}:              {rejected: 0, accepted: 1, statusCode: 0},
		{domain: "handler", scenario: "negative_declared_max_age"}:                       {rejected: 1, accepted: 0, statusCode: 0},
		{domain: "handler", scenario: "negative_max_age"}:                                {rejected: 1, accepted: 0, statusCode: 0},
		{domain: "handler", scenario: "require_fresh_activation_without_cards"}:          {rejected: 1, accepted: 0, statusCode: 0},
		{domain: "clock", scenario: "strict_zero_clock_admit_503"}:                       {rejected: 0, accepted: 1, statusCode: 503},
		{domain: "clock", scenario: "legacy_zero_clock_zero_max_age_admit_200"}:          {rejected: 0, accepted: 1, statusCode: 200},
		{domain: "declared", scenario: "protocol_declared_fresh_admit_200"}:              {rejected: 0, accepted: 1, statusCode: 200},
		{domain: "declared", scenario: "protocol_declared_stale_admit_409"}:              {rejected: 0, accepted: 1, statusCode: 409},
		{domain: "declared", scenario: "protocol_declared_missing_admit_409"}:            {rejected: 0, accepted: 1, statusCode: 409},
		{domain: "declared", scenario: "protocol_declared_negative_admit_400"}:           {rejected: 0, accepted: 1, statusCode: 400},
	}
	if len(expectedConfig) != 17 {
		t.Fatalf("expected config case table = %d, want 17", len(expectedConfig))
	}
	for key, want := range expectedConfig {
		row, ok := configRows[key]
		if !ok {
			t.Fatalf("missing config row %+v", key)
		}
		if got := parseRowInteger(t, row, "config_rejected"); got != want.rejected {
			t.Fatalf("config %+v config_rejected = %d, want %d", key, got, want.rejected)
		}
		if got := parseRowInteger(t, row, "config_accepted"); got != want.accepted {
			t.Fatalf("config %+v config_accepted = %d, want %d", key, got, want.accepted)
		}
		if got := parseRowInteger(t, row, "status_code"); got != want.statusCode {
			t.Fatalf("config %+v status_code = %d, want %d", key, got, want.statusCode)
		}
		if row.values["verdict"] != "pass" {
			t.Fatalf("config %+v verdict = %q, want pass", key, row.values["verdict"])
		}
	}

	for _, load := range []string{"slice_1", "slice_2", "slice_4"} {
		for hidden := 1; hidden <= 4; hidden++ {
			key := hiddenLookup{load: load, scenario: "hidden_" + strconv.Itoa(hidden) + "_of_4"}
			row, ok := hiddenRows[key]
			if !ok {
				t.Fatalf("missing hidden-slice row %+v", key)
			}
			if row.values["verdict"] != "fail_open_admitted" {
				t.Fatalf("hidden-slice %+v verdict = %q", key, row.values["verdict"])
			}
		}
	}

	assertKeyRows(t, activationRows, configRows, hiddenRows, index)
}

func validateActivationRow(t *testing.T, row parsedRow, key activationLookup) {
	t.Helper()
	if got := parseRowInteger(t, row, "seeds"); got != seedsPerCell {
		t.Fatalf("activation %+v seeds = %d", key, got)
	}
	if got := parseRowInteger(t, row, "trials"); got != seedsPerCell {
		t.Fatalf("activation %+v trials = %d", key, got)
	}
	trials := parseRowInteger(t, row, "trials")
	activated := parseRowInteger(t, row, "activated")
	unsafe := parseRowInteger(t, row, "unsafe_activation")
	stale := parseRowInteger(t, row, "stale_activation")
	rejected := parseRowInteger(t, row, "rejected_activation")
	pending := parseRowInteger(t, row, "pending_preserved")
	retry := parseRowInteger(t, row, "retry_success")
	deadlineMiss := parseRowInteger(t, row, "deadline_miss")
	if activated+rejected != trials {
		t.Fatalf("activation %+v activated+rejected = %d, want %d", key, activated+rejected, trials)
	}
	if unsafe > activated {
		t.Fatalf("activation %+v unsafe > activated", key)
	}
	if stale > unsafe {
		t.Fatalf("activation %+v stale > unsafe", key)
	}
	if pending > rejected {
		t.Fatalf("activation %+v pending > rejected", key)
	}
	if retry > rejected {
		t.Fatalf("activation %+v retry > rejected", key)
	}
	if deadlineMiss > rejected {
		t.Fatalf("activation %+v deadline_miss > rejected", key)
	}
	if got, want := row.values["deadline_miss_rate"], formatRate(deadlineMiss, trials); got != want {
		t.Fatalf("activation %+v deadline_miss_rate = %q, want %q", key, got, want)
	}
	wantVerdict := "fail"
	safeScenario := key.scenario == "fresh" || key.scenario == "boundary"
	if safeScenario {
		wantVerdict = "safe_activated"
	} else if key.arm == "legacy" {
		wantVerdict = "legacy_unsafe_activated"
	} else {
		wantVerdict = "rejected_recovered"
	}
	if row.values["verdict"] != wantVerdict {
		t.Fatalf("activation %+v verdict = %q, want %q", key, row.values["verdict"], wantVerdict)
	}
}

func validateConfigRow(t *testing.T, row parsedRow) {
	t.Helper()
	if got := parseRowInteger(t, row, "seeds"); got != 1 {
		t.Fatalf("config row seeds = %d, want 1", got)
	}
	if got := parseRowInteger(t, row, "trials"); got != 1 {
		t.Fatalf("config row trials = %d, want 1", got)
	}
	if got := parseRowInteger(t, row, "config_cases"); got != 1 {
		t.Fatalf("config row config_cases = %d, want 1", got)
	}
	if rejected := parseRowInteger(t, row, "config_rejected"); rejected != 0 && rejected != 1 {
		t.Fatalf("config row config_rejected = %d", rejected)
	}
	if accepted := parseRowInteger(t, row, "config_accepted"); accepted != 0 && accepted != 1 {
		t.Fatalf("config row config_accepted = %d", accepted)
	}
}

func validateHiddenRow(t *testing.T, row parsedRow) {
	t.Helper()
	if got := parseRowInteger(t, row, "seeds"); got != 1 {
		t.Fatalf("hidden row seeds = %d, want 1", got)
	}
	if got := parseRowInteger(t, row, "trials"); got != 1 {
		t.Fatalf("hidden row trials = %d, want 1", got)
	}
	for _, column := range []string{"gate_admit", "feasibility_admit", "directory_bound", "hidden_slice_admitted"} {
		if got := parseRowInteger(t, row, column); got != 1 {
			t.Fatalf("hidden row %s = %d, want 1", column, got)
		}
	}
}

func assertKeyRows(
	t *testing.T,
	activationRows map[activationLookup]parsedRow,
	configRows map[configLookup]parsedRow,
	hiddenRows map[hiddenLookup]parsedRow,
	index map[string]int,
) {
	t.Helper()

	assertRowColumns(t, activationRows[activationLookup{"light", "fresh", 1000, "legacy"}], index, map[string]string{
		"part": "activation", "load": "light", "scenario": "fresh", "max_age_millis": "1000", "arm": "legacy",
		"seeds": "20", "trials": "20", "status_code": "200", "activated": "20",
		"unsafe_activation": "0", "stale_activation": "0", "rejected_activation": "0",
		"pending_preserved": "0", "retry_success": "0", "wait_millis_mean": "0.000000",
		"deadline_miss": "0", "deadline_miss_rate": "0.000000",
		"wait_delta_millis_mean": "0.000000", "deadline_miss_delta": "0", "verdict": "safe_activated",
	})
	assertRowColumns(t, activationRows[activationLookup{"light", "expired", 1000, "legacy"}], index, map[string]string{
		"part": "activation", "load": "light", "scenario": "expired", "max_age_millis": "1000", "arm": "legacy",
		"seeds": "20", "trials": "20", "status_code": "200", "activated": "20",
		"unsafe_activation": "20", "stale_activation": "20", "rejected_activation": "0",
		"pending_preserved": "0", "retry_success": "0", "wait_millis_mean": "0.000000",
		"deadline_miss": "0", "deadline_miss_rate": "0.000000",
		"wait_delta_millis_mean": "0.000000", "deadline_miss_delta": "0", "verdict": "legacy_unsafe_activated",
	})
	assertRowColumns(t, activationRows[activationLookup{"light", "expired", 1000, "gated"}], index, map[string]string{
		"part": "activation", "load": "light", "scenario": "expired", "max_age_millis": "1000", "arm": "gated",
		"seeds": "20", "trials": "20", "status_code": "409", "activated": "0",
		"unsafe_activation": "0", "stale_activation": "0", "rejected_activation": "20",
		"pending_preserved": "20", "retry_success": "20", "wait_millis_mean": "1001.500000",
		"deadline_miss": "10", "deadline_miss_rate": "0.500000",
		"wait_delta_millis_mean": "1001.500000", "deadline_miss_delta": "10", "verdict": "rejected_recovered",
	})
	assertRowColumns(t, activationRows[activationLookup{"tight", "declared_stale", 5000, "gated"}], index, map[string]string{
		"part": "activation", "load": "tight", "scenario": "declared_stale", "max_age_millis": "5000", "arm": "gated",
		"seeds": "20", "trials": "20", "status_code": "409", "activated": "0",
		"unsafe_activation": "0", "stale_activation": "0", "rejected_activation": "20",
		"pending_preserved": "20", "retry_success": "20", "wait_millis_mean": "5001.500000",
		"deadline_miss": "10", "deadline_miss_rate": "0.500000",
		"wait_delta_millis_mean": "5001.500000", "deadline_miss_delta": "10", "verdict": "rejected_recovered",
	})
	assertRowColumns(t, activationRows[activationLookup{"medium", "measured_shortfall", 10000, "legacy"}], index, map[string]string{
		"part": "activation", "load": "medium", "scenario": "measured_shortfall", "max_age_millis": "10000", "arm": "legacy",
		"seeds": "20", "trials": "20", "status_code": "200", "activated": "20",
		"unsafe_activation": "20", "stale_activation": "0", "rejected_activation": "0",
		"pending_preserved": "0", "retry_success": "0", "wait_millis_mean": "0.000000",
		"deadline_miss": "0", "deadline_miss_rate": "0.000000",
		"wait_delta_millis_mean": "0.000000", "deadline_miss_delta": "0", "verdict": "legacy_unsafe_activated",
	})
	assertRowColumns(t, activationRows[activationLookup{"tight", "infeasible_slices", 1000, "gated"}], index, map[string]string{
		"part": "activation", "load": "tight", "scenario": "infeasible_slices", "max_age_millis": "1000", "arm": "gated",
		"seeds": "20", "trials": "20", "status_code": "409", "activated": "0",
		"unsafe_activation": "0", "stale_activation": "0", "rejected_activation": "20",
		"pending_preserved": "20", "retry_success": "20", "wait_millis_mean": "1001.500000",
		"deadline_miss": "10", "deadline_miss_rate": "0.500000",
		"wait_delta_millis_mean": "1001.500000", "deadline_miss_delta": "10", "verdict": "rejected_recovered",
	})
	assertRowColumns(t, configRows[configLookup{"config", "require_freshness_zero_max_age"}], index, map[string]string{
		"part": "config", "load": "config", "scenario": "require_freshness_zero_max_age",
		"max_age_millis": "0", "arm": "none", "seeds": "1", "trials": "1", "status_code": "0",
		"config_cases": "1", "config_rejected": "1", "config_accepted": "0", "verdict": "pass",
	})
	assertRowColumns(t, configRows[configLookup{"handler", "require_freshness_zero_max_age_allow_no_max_age"}], index, map[string]string{
		"part": "config", "load": "handler", "scenario": "require_freshness_zero_max_age_allow_no_max_age",
		"max_age_millis": "0", "arm": "none", "seeds": "1", "trials": "1", "status_code": "0",
		"config_cases": "1", "config_rejected": "0", "config_accepted": "1", "verdict": "pass",
	})
	assertRowColumns(t, configRows[configLookup{"config", "negative_declared_max_age"}], index, map[string]string{
		"part": "config", "load": "config", "scenario": "negative_declared_max_age",
		"max_age_millis": "1000", "arm": "none", "seeds": "1", "trials": "1", "status_code": "0",
		"config_cases": "1", "config_rejected": "1", "config_accepted": "0", "verdict": "pass",
	})
	assertRowColumns(t, configRows[configLookup{"clock", "strict_zero_clock_admit_503"}], index, map[string]string{
		"part": "config", "load": "clock", "scenario": "strict_zero_clock_admit_503",
		"max_age_millis": "1000", "arm": "none", "seeds": "1", "trials": "1", "status_code": "503",
		"config_cases": "1", "config_rejected": "0", "config_accepted": "1", "verdict": "pass",
	})
	assertRowColumns(t, configRows[configLookup{"declared", "protocol_declared_stale_admit_409"}], index, map[string]string{
		"part": "config", "load": "declared", "scenario": "protocol_declared_stale_admit_409",
		"max_age_millis": "1000", "arm": "none", "seeds": "1", "trials": "1", "status_code": "409",
		"config_cases": "1", "config_rejected": "0", "config_accepted": "1", "verdict": "pass",
	})
	assertRowColumns(t, hiddenRows[hiddenLookup{"slice_4", "hidden_4_of_4"}], index, map[string]string{
		"part": "hidden_slice", "load": "slice_4", "scenario": "hidden_4_of_4",
		"max_age_millis": "1000", "arm": "gated", "seeds": "1", "trials": "1", "status_code": "200",
		"gate_admit": "1", "feasibility_admit": "1", "directory_bound": "1",
		"hidden_slice_admitted": "1", "verdict": "fail_open_admitted",
	})
}

func TestHypothesesAndNonVacuity(t *testing.T) {
	header, rawRows := readCSVFile(t, bindingCSVPath)
	if len(header) != len(bindingHeader) {
		t.Fatalf("header length = %d, want %d", len(header), len(bindingHeader))
	}
	rows := make(map[activationLookup]parsedRow, 180)
	var configRows []parsedRow
	var hiddenRows []parsedRow
	for _, raw := range rawRows {
		values := make(map[string]string, len(bindingHeader))
		for position, name := range bindingHeader {
			values[name] = raw[position]
		}
		row := parsedRow{values: values, raw: raw}
		switch row.values["part"] {
		case "activation":
			key := activationLookup{
				load:         row.values["load"],
				scenario:     row.values["scenario"],
				maxAgeMillis: parseRowInteger(t, row, "max_age_millis"),
				arm:          row.values["arm"],
			}
			rows[key] = row
		case "config":
			configRows = append(configRows, row)
		case "hidden_slice":
			hiddenRows = append(hiddenRows, row)
		}
	}

	freshScenario := map[string]bool{"expired": true, "future": true, "missing": true, "declared_stale": true, "declared_missing": true}
	badScenario := map[string]bool{
		"expired": true, "future": true, "missing": true, "declared_stale": true, "declared_missing": true,
		"measured_shortfall": true, "infeasible_slices": true, "infeasible_memory": true,
	}

	safeRows, safeTrials, safeActivated := 0, 0, 0
	legacyBadRows := 0
	gatedBadRows := 0
	unsafeTotal, staleTotal := 0, 0
	rejectedTotal, pendingTotal, retryTotal := 0, 0, 0
	deadlineTotal := 0
	waitPositiveRows := 0
	for key, row := range rows {
		trials := parseRowInteger(t, row, "trials")
		activated := parseRowInteger(t, row, "activated")
		unsafe := parseRowInteger(t, row, "unsafe_activation")
		stale := parseRowInteger(t, row, "stale_activation")
		rejected := parseRowInteger(t, row, "rejected_activation")
		pending := parseRowInteger(t, row, "pending_preserved")
		retry := parseRowInteger(t, row, "retry_success")
		deadlineMiss := parseRowInteger(t, row, "deadline_miss")
		waitMean := parseRowFloat(t, row, "wait_millis_mean")
		waitDelta := parseRowFloat(t, row, "wait_delta_millis_mean")
		deadlineDelta := parseRowInteger(t, row, "deadline_miss_delta")
		if !badScenario[key.scenario] {
			safeRows++
			safeTrials += trials
			safeActivated += activated
			if activated != trials || unsafe != 0 || stale != 0 || rejected != 0 ||
				pending != 0 || retry != 0 || waitMean != 0 || deadlineMiss != 0 ||
				waitDelta != 0 || deadlineDelta != 0 || row.values["verdict"] != "safe_activated" {
				t.Fatalf("H1 failed on safe cell %+v: %v", key, row.raw)
			}
			continue
		}
		if key.arm == "legacy" {
			legacyBadRows++
			expectedStale := 0
			if freshScenario[key.scenario] {
				expectedStale = trials
			}
			if activated != trials || unsafe != trials || stale != expectedStale ||
				rejected != 0 || pending != 0 || retry != 0 || waitMean != 0 ||
				waitDelta != 0 || deadlineMiss != 0 || deadlineDelta != 0 ||
				row.values["verdict"] != "legacy_unsafe_activated" {
				t.Fatalf("H1 failed on legacy bad cell %+v: %v", key, row.raw)
			}
			unsafeTotal += unsafe
			staleTotal += stale
			continue
		}
		gatedBadRows++
		if activated != 0 || unsafe != 0 || stale != 0 || rejected != trials ||
			pending != trials || retry != trials || waitMean <= 0 ||
			math.Abs(waitDelta-waitMean) > 1e-9 || deadlineDelta != deadlineMiss ||
			row.values["verdict"] != "rejected_recovered" {
			t.Fatalf("H1/H2 failed on gated bad cell %+v: %v", key, row.raw)
		}
		if !(deadlineMiss >= 0 && deadlineMiss <= trials) {
			t.Fatalf("H2 failed on deadline miss cell %+v: %v", key, row.raw)
		}
		waitPositiveRows++
		rejectedTotal += rejected
		pendingTotal += pending
		retryTotal += retry
		deadlineTotal += deadlineMiss
	}
	if safeRows != 36 || safeTrials != 720 || safeActivated != 720 {
		t.Fatalf("H1 safe totals rows/trials/activated = %d/%d/%d, want 36/720/720", safeRows, safeTrials, safeActivated)
	}
	if legacyBadRows != 72 || gatedBadRows != 72 {
		t.Fatalf("H1 bad rows legacy/gated = %d/%d, want 72/72", legacyBadRows, gatedBadRows)
	}
	if unsafeTotal != 1440 || staleTotal != 900 {
		t.Fatalf("H1 unsafe/stale totals = %d/%d, want 1440/900", unsafeTotal, staleTotal)
	}
	if rejectedTotal != 1440 || pendingTotal != 1440 || retryTotal != 1440 {
		t.Fatalf("H1/H2 rejected/pending/retry totals = %d/%d/%d, want 1440/1440/1440", rejectedTotal, pendingTotal, retryTotal)
	}
	if waitPositiveRows != 72 {
		t.Fatalf("H2 wait-positive rows = %d, want 72", waitPositiveRows)
	}
	if deadlineTotal != 696 {
		t.Fatalf("H2 deadline misses = %d, want 696", deadlineTotal)
	}
	if deadlineTotal <= 0 || deadlineTotal >= retryTotal {
		t.Fatalf("H2 deadline misses = %d, want between 0 and %d", deadlineTotal, retryTotal)
	}

	// Pair deltas on every activation cell.
	for _, load := range []string{"light", "medium", "tight"} {
		for _, scenario := range []string{
			"fresh", "boundary", "expired", "future", "missing",
			"declared_stale", "declared_missing", "measured_shortfall",
			"infeasible_slices", "infeasible_memory",
		} {
			for _, maxAge := range []int{1000, 5000, 10000} {
				legacy := rows[activationLookup{load, scenario, maxAge, "legacy"}]
				gated := rows[activationLookup{load, scenario, maxAge, "gated"}]
				if parseRowFloat(t, legacy, "wait_millis_mean") != 0 ||
					parseRowInteger(t, legacy, "deadline_miss_delta") != 0 ||
					parseRowFloat(t, legacy, "wait_delta_millis_mean") != 0 {
					t.Fatalf("legacy delta cell %s/%s/%d is nonzero: %v", load, scenario, maxAge, legacy.raw)
				}
				wantWaitDelta := parseRowFloat(t, gated, "wait_millis_mean") - parseRowFloat(t, legacy, "wait_millis_mean")
				if got := parseRowFloat(t, gated, "wait_delta_millis_mean"); math.Abs(got-wantWaitDelta) > 1e-9 {
					t.Fatalf("gated wait delta %s/%s/%d = %v, want %v", load, scenario, maxAge, got, wantWaitDelta)
				}
				wantMissDelta := parseRowInteger(t, gated, "deadline_miss") - parseRowInteger(t, legacy, "deadline_miss")
				if got := parseRowInteger(t, gated, "deadline_miss_delta"); got != wantMissDelta {
					t.Fatalf("gated deadline delta %s/%s/%d = %d, want %d", load, scenario, maxAge, got, wantMissDelta)
				}
			}
		}
	}

	// H3 config validation and declared propagation counts.
	if len(configRows) != 17 {
		t.Fatalf("H3 config rows = %d, want 17", len(configRows))
	}
	configRejected, configAccepted := 0, 0
	statusCounts := make(map[int]int)
	for _, row := range configRows {
		if row.values["verdict"] != "pass" {
			t.Fatalf("H3 config row failed: %v", row.raw)
		}
		configRejected += parseRowInteger(t, row, "config_rejected")
		configAccepted += parseRowInteger(t, row, "config_accepted")
		statusCounts[parseRowInteger(t, row, "status_code")]++
	}
	if configRejected != 7 || configAccepted != 10 {
		t.Fatalf("H3 config rejected/accepted = %d/%d, want 7/10", configRejected, configAccepted)
	}
	wantStatusCounts := map[int]int{0: 11, 200: 2, 400: 1, 409: 2, 503: 1}
	for status, want := range wantStatusCounts {
		if statusCounts[status] != want {
			t.Fatalf("H3 status %d count = %d, want %d (all=%v)", status, statusCounts[status], want, statusCounts)
		}
	}
	if len(statusCounts) != len(wantStatusCounts) {
		t.Fatalf("H3 status kinds = %v, want %v", statusCounts, wantStatusCounts)
	}

	// H4 hidden-slice boundary.
	if len(hiddenRows) != 12 {
		t.Fatalf("H4 hidden rows = %d, want 12", len(hiddenRows))
	}
	hiddenAdmitted := 0
	for _, row := range hiddenRows {
		if row.values["verdict"] != "fail_open_admitted" ||
			parseRowInteger(t, row, "gate_admit") != 1 ||
			parseRowInteger(t, row, "feasibility_admit") != 1 ||
			parseRowInteger(t, row, "directory_bound") != 1 ||
			parseRowInteger(t, row, "hidden_slice_admitted") != 1 {
			t.Fatalf("H4 failed hidden row: %v", row.raw)
		}
		hiddenAdmitted += parseRowInteger(t, row, "hidden_slice_admitted")
	}
	if hiddenAdmitted != 12 {
		t.Fatalf("H4 hidden admitted = %d, want 12", hiddenAdmitted)
	}

	// Non-vacuity: every observed category is present.
	if safeActivated == 0 || unsafeTotal == 0 || staleTotal == 0 ||
		rejectedTotal == 0 || pendingTotal == 0 || retryTotal == 0 ||
		deadlineTotal == 0 || configRejected == 0 || configAccepted == 0 || hiddenAdmitted == 0 {
		t.Fatalf("non-vacuity failed: safe=%d unsafe=%d stale=%d rejected=%d pending=%d retry=%d miss=%d config=%d/%d hidden=%d",
			safeActivated, unsafeTotal, staleTotal, rejectedTotal, pendingTotal, retryTotal,
			deadlineTotal, configRejected, configAccepted, hiddenAdmitted)
	}
}

func TestRepeatArtifactsMatch(t *testing.T) {
	base := readFile(t, bindingCSVPath)
	repeat := readFile(t, bindingRepeatCSVPath)
	if !bytes.Equal(base, repeat) {
		t.Fatalf("repeat mismatch: %s and %s differ", bindingCSVPath, bindingRepeatCSVPath)
	}
	for _, file := range []struct {
		path string
		data []byte
	}{{bindingCSVPath, base}, {bindingRepeatCSVPath, repeat}} {
		sum := sha256.Sum256(file.data)
		if got := hex.EncodeToString(sum[:]); got != bindingCSVSHA256 {
			t.Fatalf("%s SHA-256 = %s, want %s", file.path, got, bindingCSVSHA256)
		}
	}
}

func TestRunnerMatchesRecordedArtifacts(t *testing.T) {
	rows, err := runExperiment()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != bindingDataRows {
		t.Fatalf("runner rows = %d, want %d", len(rows), bindingDataRows)
	}
	path := filepath.Join(t.TempDir(), "binding-freshness.csv")
	if err := writeCSV(path, rows); err != nil {
		t.Fatal(err)
	}
	fresh := readFile(t, path)
	recorded := readFile(t, bindingCSVPath)
	if !bytes.Equal(fresh, recorded) {
		t.Fatalf("runner output differs from recorded %s", bindingCSVPath)
	}
}

func assertRowColumns(t *testing.T, row parsedRow, index map[string]int, expected map[string]string) {
	t.Helper()
	if len(row.raw) == 0 {
		t.Fatal("missing row")
	}
	for column, want := range expected {
		position, ok := index[column]
		if !ok {
			t.Fatalf("unknown column %q", column)
		}
		if got := row.raw[position]; got != want {
			t.Fatalf("row %s/%s/%s %s = %q, want %q (row=%v)",
				row.values["part"], row.values["load"], row.values["scenario"], column, got, want, row.raw)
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

func parseRowInteger(t *testing.T, row parsedRow, column string) int {
	t.Helper()
	raw, ok := row.values[column]
	if !ok {
		t.Fatalf("unknown column %q", column)
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("column %s = %q: %v", column, raw, err)
	}
	return value
}

func parseRowFloat(t *testing.T, row parsedRow, column string) float64 {
	t.Helper()
	raw, ok := row.values[column]
	if !ok {
		t.Fatalf("unknown column %q", column)
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("column %s = %q: %v", column, raw, err)
	}
	return value
}
