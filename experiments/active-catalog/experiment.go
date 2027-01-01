package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/catalog"
)

const (
	evidenceClass      = "deterministic_model"
	experimentSeed     = int64(20270101)
	trialsPerScenario  = 3
	scenarioFresh      = "fresh_merge"
	scenarioStaleness  = "staleness_and_missing"
	scenarioConflicts  = "conflicts_and_order"
	scenarioLeases     = "lease_reconciliation"
	scenarioValidation = "validation"

	armDeclaredMeasured     = "declared_and_measured"
	armStaticDeclared       = "static_declared"
	armSliceMinimum         = "slice_minimum"
	armStaleMeasured        = "stale_measured"
	armFutureMeasured       = "future_measured"
	armStaleDeclared        = "stale_declared"
	armMissingDeclared      = "missing_declared"
	armMissingMeasured      = "missing_measured"
	armIdentityMismatch     = "identity_mismatch"
	armDuplicateAcrossViews = "duplicate_across_views"
	armDelimiterCollision   = "equal_rank_delimiter_collision"
	armEpochSupersedes      = "epoch_supersedes"
	armMatchedLease         = "matched_lease"
	armMeasuredExceedsLease = "measured_exceeds_lease"
	armLeaseExceedsMeasured = "lease_exceeds_measured"
	armOrphanMemoryOnly     = "orphan_memory_only"
	armOrphanSlicesOnly     = "orphan_slices_only"
	armInvalidConfig        = "invalid_config"
	armInvalidDeclared      = "invalid_declared"
	armInvalidMeasured      = "invalid_measured"
	armInvalidLease         = "invalid_lease"
	armDuplicateLease       = "duplicate_lease"
)

type metricRow struct {
	Scenario      string
	Arm           string
	Trial         int
	EvidenceClass string
	Metric        string
	Observed      int64
	Expected      int64
	Pass          bool
}

type checkResult struct {
	Metric   string
	Observed int64
	Expected int64
}

type armRunner struct {
	Name string
	Run  func() ([]checkResult, error)
}

type scenarioRunner struct {
	Name string
	Arms []armRunner
}

var resultHeader = []string{
	"scenario", "arm", "trial", "evidence_class", "metric", "observed", "expected", "pass",
}

func scenarioRunners() []scenarioRunner {
	return []scenarioRunner{
		{Name: scenarioFresh, Arms: []armRunner{
			{Name: armDeclaredMeasured, Run: runDeclaredMeasured},
			{Name: armStaticDeclared, Run: runStaticDeclared},
			{Name: armSliceMinimum, Run: runSliceMinimum},
		}},
		{Name: scenarioStaleness, Arms: []armRunner{
			{Name: armStaleMeasured, Run: runStaleMeasured},
			{Name: armFutureMeasured, Run: runFutureMeasured},
			{Name: armStaleDeclared, Run: runStaleDeclared},
			{Name: armMissingDeclared, Run: runMissingDeclared},
			{Name: armMissingMeasured, Run: runMissingMeasured},
		}},
		{Name: scenarioConflicts, Arms: []armRunner{
			{Name: armIdentityMismatch, Run: runIdentityMismatch},
			{Name: armDuplicateAcrossViews, Run: runDuplicateAcrossViews},
			{Name: armDelimiterCollision, Run: runDelimiterCollision},
			{Name: armEpochSupersedes, Run: runEpochSupersedes},
		}},
		{Name: scenarioLeases, Arms: []armRunner{
			{Name: armMatchedLease, Run: runMatchedLease},
			{Name: armMeasuredExceedsLease, Run: runMeasuredExceedsLease},
			{Name: armLeaseExceedsMeasured, Run: runLeaseExceedsMeasured},
			{Name: armOrphanMemoryOnly, Run: runOrphanMemoryOnly},
			{Name: armOrphanSlicesOnly, Run: runOrphanSlicesOnly},
		}},
		{Name: scenarioValidation, Arms: []armRunner{
			{Name: armInvalidConfig, Run: runInvalidConfig},
			{Name: armInvalidDeclared, Run: runInvalidDeclared},
			{Name: armInvalidMeasured, Run: runInvalidMeasured},
			{Name: armInvalidLease, Run: runInvalidLease},
			{Name: armDuplicateLease, Run: runDuplicateLease},
		}},
	}
}

func runExperiment() ([]metricRow, error) {
	rows := make([]metricRow, 0)
	for _, scenario := range scenarioRunners() {
		for _, arm := range scenario.Arms {
			for trial := 1; trial <= trialsPerScenario; trial++ {
				checks, err := arm.Run()
				if err != nil {
					return nil, fmt.Errorf("%s/%s trial %d: %w", scenario.Name, arm.Name, trial, err)
				}
				for _, check := range checks {
					rows = append(rows, metricRow{
						Scenario: scenario.Name, Arm: arm.Name, Trial: trial,
						EvidenceClass: evidenceClass, Metric: check.Metric,
						Observed: check.Observed, Expected: check.Expected,
						Pass: check.Observed == check.Expected,
					})
				}
			}
		}
	}
	return rows, nil
}

func renderCSV(rows []metricRow) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(resultHeader); err != nil {
		return nil, fmt.Errorf("write CSV header: %w", err)
	}
	for _, row := range rows {
		record := []string{
			row.Scenario, row.Arm, strconv.Itoa(row.Trial), row.EvidenceClass,
			row.Metric, strconv.FormatInt(row.Observed, 10),
			strconv.FormatInt(row.Expected, 10), strconv.FormatBool(row.Pass),
		}
		if err := writer.Write(record); err != nil {
			return nil, fmt.Errorf("write CSV row: %w", err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("flush CSV: %w", err)
	}
	return buffer.Bytes(), nil
}

func renderSummary(rows []metricRow, csvData []byte, repeatMatches bool) []byte {
	failures := failedCheckCount(rows)
	digest := sha256.Sum256(csvData)
	criteria := "pass"
	if failures != 0 || !repeatMatches {
		criteria = "fail"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "runner=experiments/active-catalog\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClass)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "trials_per_scenario=%d\n", trialsPerScenario)
	fmt.Fprintf(&builder, "scenarios=%d\n", len(scenarioRunners()))
	fmt.Fprintf(&builder, "arms=%d\n", countArms())
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	fmt.Fprintf(&builder, "fresh_ok=%d\n", sumMetric(rows, scenarioFresh, armDeclaredMeasured, "fresh_ok"))
	fmt.Fprintf(&builder, "static_ok=%d\n", sumMetric(rows, scenarioFresh, armStaticDeclared, "static_ok"))
	fmt.Fprintf(&builder, "conflicts_detected=%d\n", sumMetric(rows, scenarioConflicts, armIdentityMismatch, "identity_conflict"))
	fmt.Fprintf(&builder, "delimiter_order_invariant=%d\n", sumMetric(rows, scenarioConflicts, armDelimiterCollision, "order_invariant"))
	fmt.Fprintf(&builder, "orphan_resources_reported=%d\n", sumMetric(rows, scenarioLeases, armOrphanMemoryOnly, "orphan_memory")+sumMetric(rows, scenarioLeases, armOrphanSlicesOnly, "orphan_slices"))
	fmt.Fprintf(&builder, "csv_sha256=%s\n", hex.EncodeToString(digest[:]))
	fmt.Fprintf(&builder, "repeat_matches=%t\n", repeatMatches)
	fmt.Fprintf(&builder, "criteria=%s\n", criteria)
	return []byte(builder.String())
}

func failedCheckCount(rows []metricRow) int {
	count := 0
	for _, row := range rows {
		if !row.Pass {
			count++
		}
	}
	return count
}

func countArms() int {
	count := 0
	for _, scenario := range scenarioRunners() {
		count += len(scenario.Arms)
	}
	return count
}

func sumMetric(rows []metricRow, scenario, arm, metric string) int64 {
	var total int64
	for _, row := range rows {
		if row.Scenario == scenario && row.Arm == arm && row.Metric == metric {
			total += row.Observed
		}
	}
	return total
}

func parentDirectory(path string) string {
	return filepath.Dir(path)
}

func check(metric string, observed, expected int64) checkResult {
	return checkResult{Metric: metric, Observed: observed, Expected: expected}
}

func boolValue(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func errorIs(err, target error) int64 {
	return boolValue(errors.Is(err, target))
}

func testConfig() catalog.Config {
	return catalog.Config{NowMillis: 2000, MaxAgeMillis: 1000, DeclaredMaxAgeMillis: 1500}
}

func declaredA() catalog.DeclaredSample {
	return catalog.DeclaredSample{
		Cluster: "cluster-a", Node: "node-a", Zone: "zone-a", CardID: "card-a",
		UUID: "GPU-A", PCIAddress: "0000:01:00.0", Owner: "lease", Form: catalog.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, FreeSlices: 3, FreeMemoryMiB: 6144,
		SampledAtMillis: 1500, Epoch: 1, Sequence: 1,
	}
}

func measuredA() catalog.MeasuredSample {
	return catalog.MeasuredSample{
		Cluster: "cluster-a", Node: "node-a", Zone: "zone-a", CardID: "card-a",
		UUID: "GPU-A", PCIAddress: "0000:01:00.0", Owner: "lease", Form: catalog.FormTimeSlice,
		SliceCount: 4, MemoryMiB: 8192, FreeSlices: 2, UsedSlices: 2, SliceKnown: true,
		FreeMemoryMiB: 4096, UsedMemoryMiB: 4096, SampledAtMillis: 1600, Epoch: 1, Sequence: 1,
	}
}

func leaseA() catalog.LeaseSample {
	return catalog.LeaseSample{ID: "lease-1", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: 2, MemoryMiB: 4096}
}

func hasDiff(snapshot catalog.Snapshot, kind, cardID string) bool {
	for _, diff := range snapshot.Differences {
		if diff.Kind == kind && (cardID == "" || diff.CardID == cardID) {
			return true
		}
	}
	return false
}

func diffCount(snapshot catalog.Snapshot, kind, cardID string) int64 {
	var count int64
	for _, diff := range snapshot.Differences {
		if diff.Kind == kind && (cardID == "" || diff.CardID == cardID) {
			count++
		}
	}
	return count
}

func orphanResourceCount(snapshot catalog.Snapshot, cardID, resource string) int64 {
	var count int64
	for _, diff := range snapshot.Differences {
		if diff.Kind == catalog.DifferenceOrphanLease && diff.CardID == cardID && diff.Resource == resource {
			count++
		}
	}
	return count
}

func runDeclaredMeasured() ([]checkResult, error) {
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measuredA()}, []catalog.LeaseSample{leaseA()})
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("fresh_ok", boolValue(len(snapshot.Entries) == 1 && entry.Status == catalog.StatusOK && len(snapshot.Differences) == 0), 1),
		check("declared_free", entry.DeclaredFreeMiB, 6144),
		check("measured_free", entry.MeasuredFreeMiB, 4096),
		check("gap", entry.GapMiB, 2048),
		check("available", entry.AvailableFreeMiB, 4096),
		check("available_slices", int64(entry.AvailableFreeSlices), 2),
		check("lease_memory_match", entry.LeaseMemoryDifferenceMiB, 0),
		check("lease_slice_match", int64(entry.LeaseSliceDifference), 0),
	}, nil
}

func runStaticDeclared() ([]checkResult, error) {
	declared := declaredA()
	declared.Static = true
	declared.SampledAtMillis = 0
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declared}, []catalog.MeasuredSample{measuredA()}, nil)
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("static_ok", boolValue(entry.Status == catalog.StatusOK && !entry.DeclaredStale && entry.AvailableFreeMiB == 4096 && !hasDiff(snapshot, catalog.DifferenceStaleDeclared, "card-a")), 1),
	}, nil
}

func runSliceMinimum() ([]checkResult, error) {
	declared := declaredA()
	declared.FreeSlices = 2
	measured := measuredA()
	measured.FreeSlices = 3
	measured.UsedSlices = 1
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declared}, []catalog.MeasuredSample{measured}, nil)
	if err != nil {
		return nil, err
	}
	return []checkResult{check("available_slices_min", int64(snapshot.Entries[0].AvailableFreeSlices), 2)}, nil
}

func runStaleMeasured() ([]checkResult, error) {
	measured := measuredA()
	measured.SampledAtMillis = 500
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measured}, nil)
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("status_stale", boolValue(entry.Status == catalog.StatusStale && entry.MeasuredStale && entry.AvailableFreeMiB == 0), 1),
		check("stale_measured_diff", diffCount(snapshot, catalog.DifferenceStaleMeasured, "card-a"), 1),
	}, nil
}

func runFutureMeasured() ([]checkResult, error) {
	measured := measuredA()
	measured.SampledAtMillis = 3000
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measured}, nil)
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("future_stale", boolValue(entry.Status == catalog.StatusStale && entry.MeasuredStale && entry.AvailableFreeMiB == 0), 1),
		check("stale_measured_diff", diffCount(snapshot, catalog.DifferenceStaleMeasured, "card-a"), 1),
	}, nil
}

func runStaleDeclared() ([]checkResult, error) {
	declared := declaredA()
	declared.SampledAtMillis = 400
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declared}, []catalog.MeasuredSample{measuredA()}, nil)
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("declared_stale", boolValue(entry.Status == catalog.StatusStale && entry.DeclaredStale && entry.AvailableFreeMiB == 0), 1),
		check("stale_declared_diff", diffCount(snapshot, catalog.DifferenceStaleDeclared, "card-a"), 1),
	}, nil
}

func runMissingDeclared() ([]checkResult, error) {
	snapshot, err := catalog.Reconcile(testConfig(), nil, []catalog.MeasuredSample{measuredA()}, nil)
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("status_missing_declared", boolValue(snapshot.Entries[0].Status == catalog.StatusMissingDeclared && snapshot.Entries[0].AvailableFreeMiB == 0), 1),
		check("missing_declared_diff", diffCount(snapshot, catalog.DifferenceMissingDeclared, "card-a"), 1),
	}, nil
}

func runMissingMeasured() ([]checkResult, error) {
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, nil, nil)
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("status_missing_measured", boolValue(snapshot.Entries[0].Status == catalog.StatusMissingMeasured && snapshot.Entries[0].AvailableFreeMiB == 0), 1),
		check("missing_measured_diff", diffCount(snapshot, catalog.DifferenceMissingMeasured, "card-a"), 1),
	}, nil
}

func runIdentityMismatch() ([]checkResult, error) {
	declared := declaredA()
	measured := measuredA()
	measured.UUID = "GPU-OTHER"
	measured.PCIAddress = "0000:09:00.0"
	measured.Owner = "dra"
	measured.Zone = "zone-b"
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declared}, []catalog.MeasuredSample{measured}, nil)
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("identity_conflict", boolValue(entry.Status == catalog.StatusConflict && entry.AvailableFreeMiB == 0), 1),
		check("uuid_mismatch", diffCount(snapshot, catalog.DifferenceUUIDMismatch, "card-a"), 1),
		check("pci_mismatch", diffCount(snapshot, catalog.DifferencePCIMismatch, "card-a"), 1),
		check("owner_mismatch", diffCount(snapshot, catalog.DifferenceOwnerMismatch, "card-a"), 1),
		check("zone_mismatch", diffCount(snapshot, catalog.DifferenceZoneMismatch, "card-a"), 1),
	}, nil
}

func runDuplicateAcrossViews() ([]checkResult, error) {
	declaredFirst := declaredA()
	declaredFirst.UUID = "GPU-SHARED"
	declaredFirst.PCIAddress = "0000:aa:00.0"
	measuredFirst := measuredA()
	measuredFirst.UUID = "GPU-SECOND"
	measuredFirst.PCIAddress = "0000:bb:00.0"
	declaredSecond := declaredA()
	declaredSecond.CardID = "card-b"
	declaredSecond.UUID = "GPU-SECOND"
	declaredSecond.PCIAddress = "0000:bb:00.0"
	measuredSecond := measuredA()
	measuredSecond.CardID = "card-b"
	measuredSecond.UUID = "GPU-SECOND"
	measuredSecond.PCIAddress = "0000:bb:00.0"
	snapshot, err := catalog.Reconcile(testConfig(),
		[]catalog.DeclaredSample{declaredFirst, declaredSecond},
		[]catalog.MeasuredSample{measuredFirst, measuredSecond}, nil)
	if err != nil {
		return nil, err
	}
	conflictEntries := 0
	for _, entry := range snapshot.Entries {
		if entry.Status == catalog.StatusConflict {
			conflictEntries++
		}
	}
	return []checkResult{
		check("conflict_entries", int64(conflictEntries), 2),
		check("duplicate_uuid_diffs", diffCount(snapshot, catalog.DifferenceDuplicateUUID, ""), 2),
		check("duplicate_pci_diffs", diffCount(snapshot, catalog.DifferenceDuplicatePCI, ""), 2),
	}, nil
}

func runDelimiterCollision() ([]checkResult, error) {
	first := declaredA()
	first.Zone = "z|card-a"
	first.UUID = "x"
	first.PCIAddress = "y"
	first.Owner = "o"
	second := declaredA()
	second.Zone = "z"
	second.UUID = "card-a"
	second.PCIAddress = "x"
	second.Owner = "y|o"
	forward, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{first, second}, []catalog.MeasuredSample{measuredA()}, nil)
	if err != nil {
		return nil, err
	}
	reverse, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{second, first}, []catalog.MeasuredSample{measuredA()}, nil)
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("conflict_reported", boolValue(forward.Entries[0].Status == catalog.StatusConflict && hasDiff(forward, catalog.DifferenceConflictingSample, "card-a")), 1),
		check("order_invariant", boolValue(reflect.DeepEqual(forward, reverse)), 1),
	}, nil
}

func runEpochSupersedes() ([]checkResult, error) {
	older := declaredA()
	older.Epoch = 1
	older.Sequence = 1
	older.FreeMemoryMiB = 2048
	newer := declaredA()
	newer.Epoch = 2
	newer.Sequence = 1
	newer.FreeMemoryMiB = 6144
	forward, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{older, newer}, []catalog.MeasuredSample{measuredA()}, nil)
	if err != nil {
		return nil, err
	}
	reverse, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{newer, older}, []catalog.MeasuredSample{measuredA()}, nil)
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("newer_epoch_selected", forward.Entries[0].DeclaredFreeMiB, 6144),
		check("superseded_count", int64(forward.Summary.SupersededDeclared), 1),
		check("order_invariant", boolValue(reflect.DeepEqual(forward, reverse)), 1),
	}, nil
}

func runMatchedLease() ([]checkResult, error) {
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measuredA()}, []catalog.LeaseSample{leaseA()})
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("lease_memory", entry.LeaseMemoryMiB, 4096),
		check("lease_slices", int64(entry.LeaseSlices), 2),
		check("no_lease_difference", boolValue(entry.LeaseMemoryDifferenceMiB == 0 && entry.LeaseSliceDifference == 0 && len(snapshot.Differences) == 0), 1),
	}, nil
}

func runMeasuredExceedsLease() ([]checkResult, error) {
	lease := catalog.LeaseSample{ID: "lease-under", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: 1, MemoryMiB: 2048}
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measuredA()}, []catalog.LeaseSample{lease})
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("lease_memory_difference", entry.LeaseMemoryDifferenceMiB, 2048),
		check("lease_slice_difference", int64(entry.LeaseSliceDifference), 1),
		check("measured_exceeds_lease", diffCount(snapshot, catalog.DifferenceMeasuredExceedsLease, "card-a"), 2),
	}, nil
}

func runLeaseExceedsMeasured() ([]checkResult, error) {
	lease := catalog.LeaseSample{ID: "lease-over", Cluster: "cluster-a", Node: "node-a", CardID: "card-a", Slices: 4, MemoryMiB: 8192}
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measuredA()}, []catalog.LeaseSample{lease})
	if err != nil {
		return nil, err
	}
	entry := snapshot.Entries[0]
	return []checkResult{
		check("lease_memory_difference", entry.LeaseMemoryDifferenceMiB, -4096),
		check("lease_slice_difference", int64(entry.LeaseSliceDifference), -2),
		check("lease_exceeds_measured", diffCount(snapshot, catalog.DifferenceLeaseExceedsMeasured, "card-a"), 2),
	}, nil
}

func runOrphanMemoryOnly() ([]checkResult, error) {
	lease := catalog.LeaseSample{ID: "lease-orphan-memory", Cluster: "cluster-a", Node: "node-a", CardID: "card-missing", MemoryMiB: 1024}
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measuredA()}, []catalog.LeaseSample{lease})
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("orphan_memory", orphanResourceCount(snapshot, "card-missing", "memory_mib"), 1),
		check("orphan_resource", boolValue(orphanResourceCount(snapshot, "card-missing", "memory_mib") == 1 && orphanResourceCount(snapshot, "card-missing", "slices") == 0), 1),
	}, nil
}

func runOrphanSlicesOnly() ([]checkResult, error) {
	lease := catalog.LeaseSample{ID: "lease-orphan-slices", Cluster: "cluster-a", Node: "node-a", CardID: "card-missing", Slices: 2}
	snapshot, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declaredA()}, []catalog.MeasuredSample{measuredA()}, []catalog.LeaseSample{lease})
	if err != nil {
		return nil, err
	}
	return []checkResult{
		check("orphan_slices", orphanResourceCount(snapshot, "card-missing", "slices"), 1),
		check("orphan_resource", boolValue(orphanResourceCount(snapshot, "card-missing", "slices") == 1 && orphanResourceCount(snapshot, "card-missing", "memory_mib") == 0), 1),
	}, nil
}

func runInvalidConfig() ([]checkResult, error) {
	_, err := catalog.Reconcile(catalog.Config{NowMillis: 1}, nil, nil, nil)
	return []checkResult{check("config_rejected", errorIs(err, catalog.ErrInvalidConfig), 1)}, nil
}

func runInvalidDeclared() ([]checkResult, error) {
	declared := declaredA()
	declared.Static = true
	declared.SampledAtMillis = 1500
	_, err := catalog.Reconcile(testConfig(), []catalog.DeclaredSample{declared}, nil, nil)
	return []checkResult{check("declared_rejected", errorIs(err, catalog.ErrInvalidSample), 1)}, nil
}

func runInvalidMeasured() ([]checkResult, error) {
	measured := measuredA()
	measured.SliceKnown = true
	measured.FreeSlices = 1
	measured.UsedSlices = 1
	_, err := catalog.Reconcile(testConfig(), nil, []catalog.MeasuredSample{measured}, nil)
	return []checkResult{check("measured_rejected", errorIs(err, catalog.ErrInvalidSample), 1)}, nil
}

func runInvalidLease() ([]checkResult, error) {
	_, err := catalog.Reconcile(testConfig(), nil, nil, []catalog.LeaseSample{{ID: "lease-empty", Cluster: "cluster-a", Node: "node-a", CardID: "card-a"}})
	return []checkResult{check("lease_rejected", errorIs(err, catalog.ErrInvalidLease), 1)}, nil
}

func runDuplicateLease() ([]checkResult, error) {
	lease := leaseA()
	lease.ID = "lease-dup"
	_, err := catalog.Reconcile(testConfig(), nil, nil, []catalog.LeaseSample{lease, lease})
	return []checkResult{check("duplicate_rejected", errorIs(err, catalog.ErrDuplicateLease), 1)}, nil
}
