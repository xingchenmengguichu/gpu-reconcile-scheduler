package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/regionalplan"
)

const (
	evidenceClass     = "deterministic_model"
	experimentSeed    = int64(20270101)
	trialsPerScenario = 3

	scenarioHappy          = "prepare_deliver_settle"
	scenarioRejections     = "rejection_compensation"
	scenarioRecovery       = "lost_result_and_partition"
	scenarioBounds         = "identifier_and_overflow_bounds"
	scenarioEvidenceReport = "evidence_copy_and_report_order"

	armHappyPath           = "happy_path"
	armStaleEpoch          = "stale_epoch_before_sync"
	armStaleEpochAfterSync = "stale_epoch_after_sync"
	armStalePlan           = "stale_plan"
	armInsufficientLocal   = "insufficient_local_capacity"
	armLostResult          = "lost_result_replay"
	armPartitionedRelease  = "partitioned_release"
	armPlanIDOversized     = "plan_id_oversized"
	armLeaseIDOversized    = "lease_id_oversized"
	armApplyOversizedLease = "apply_oversized_lease_id"
	armCapacityOverflow    = "capacity_overflow"
	armReleaseEvidenceCopy = "release_evidence_copy"
	armReportDeterministic = "report_deterministic_order"

	regionA   = "region-a"
	tenantA   = "tenant-a"
	logicalAt = int64(1500)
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
		{Name: scenarioHappy, Arms: []armRunner{{Name: armHappyPath, Run: runHappyPath}}},
		{Name: scenarioRejections, Arms: []armRunner{
			{Name: armStaleEpoch, Run: runStaleEpoch},
			{Name: armStaleEpochAfterSync, Run: runStaleEpochAfterSync},
			{Name: armStalePlan, Run: runStalePlan},
			{Name: armInsufficientLocal, Run: runInsufficientLocal},
		}},
		{Name: scenarioRecovery, Arms: []armRunner{
			{Name: armLostResult, Run: runLostResult},
			{Name: armPartitionedRelease, Run: runPartitionedRelease},
		}},
		{Name: scenarioBounds, Arms: []armRunner{
			{Name: armPlanIDOversized, Run: runPlanIDOversized},
			{Name: armLeaseIDOversized, Run: runLeaseIDOversized},
			{Name: armApplyOversizedLease, Run: runApplyOversizedLease},
			{Name: armCapacityOverflow, Run: runCapacityOverflow},
		}},
		{Name: scenarioEvidenceReport, Arms: []armRunner{
			{Name: armReleaseEvidenceCopy, Run: runReleaseEvidenceCopy},
			{Name: armReportDeterministic, Run: runReportDeterministic},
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
	fmt.Fprintf(&builder, "runner=experiments/active-regional-plan\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClass)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "trials_per_scenario=%d\n", trialsPerScenario)
	fmt.Fprintf(&builder, "scenarios=%d\n", len(scenarioRunners()))
	fmt.Fprintf(&builder, "arms=%d\n", countArms())
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	fmt.Fprintf(&builder, "happy_deliveries=%d\n", sumMetric(rows, scenarioHappy, armHappyPath, "delivered"))
	fmt.Fprintf(&builder, "epoch_sync_compensations=%d\n", sumMetric(rows, scenarioRejections, armStaleEpochAfterSync, "compensation_verified"))
	fmt.Fprintf(&builder, "lost_result_converged=%d\n", sumMetric(rows, scenarioRecovery, armLostResult, "converged"))
	fmt.Fprintf(&builder, "partitioned_release_converged=%d\n", sumMetric(rows, scenarioRecovery, armPartitionedRelease, "converged"))
	fmt.Fprintf(&builder, "overflow_rejected=%d\n", sumMetric(rows, scenarioBounds, armCapacityOverflow, "overflow_rejected"))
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

func errorNil(err error) int64 {
	return boolValue(err == nil)
}

func errorIs(err, target error) int64 {
	return boolValue(errors.Is(err, target))
}

func newControllerAndLocal() (*regionalplan.Controller, *regionalplan.LocalAuthority, error) {
	controller := regionalplan.NewController()
	if err := controller.OpenRegion(regionA, 2, 4096, 1000); err != nil {
		return nil, nil, err
	}
	if err := controller.SetQuota(tenantA, 2, 4096, 1000); err != nil {
		return nil, nil, err
	}
	local, err := regionalplan.NewLocalAuthority(regionA, 2, 4096, 1)
	if err != nil {
		return nil, nil, err
	}
	return controller, local, nil
}

func balance(controller *regionalplan.Controller, account string, resource capacityledger.Resource) int64 {
	return controller.Ledger().Ledger().Balance(account, resource)
}

func diffCount(diffs []capacityledger.Difference, kind string) int64 {
	var count int64
	for _, diff := range diffs {
		if diff.Kind == kind {
			count++
		}
	}
	return count
}

func runHappyPath() ([]checkResult, error) {
	controller, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	plan, err := controller.Prepare(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		return nil, err
	}
	checks := []checkResult{
		check("plan_id", boolValue(plan.ID == "plan:region-a:res-1"), 1),
		check("free_after_prepare", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 1),
	}
	result, err := controller.Deliver(plan, local)
	if err != nil {
		return nil, err
	}
	checks = append(checks,
		check("delivered", boolValue(result.LeaseID == "lease:region-a:res-1" && result.ReservationID == "res-1"), 1),
		check("ledger_inuse", balance(controller, capacityledger.InUseAccount(regionA, tenantA), capacityledger.ResourceCards), 1),
		check("local_leases", int64(len(local.Leases())), 1),
	)
	replayed, err := controller.Deliver(plan, local)
	checks = append(checks,
		check("replay_accepted", errorNil(err), 1),
		check("replay_same_result", boolValue(replayed == result), 1),
		check("reconcile_clean", int64(len(controller.Reconcile(local))), 0),
	)
	return checks, nil
}

func runStaleEpoch() ([]checkResult, error) {
	controller, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	plan, err := controller.Prepare(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		return nil, err
	}
	if err := local.BumpEpoch(2); err != nil {
		return nil, err
	}
	_, deliverErr := controller.Deliver(plan, local)
	return []checkResult{
		check("rejected_epoch", errorIs(deliverErr, regionalplan.ErrEpochMismatch), 1),
		check("compensated", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 2),
		check("quota_restored", balance(controller, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceCards), 2),
		check("no_local_lease", int64(len(local.Leases())), 0),
	}, nil
}

func runStaleEpochAfterSync() ([]checkResult, error) {
	controller, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	plan, err := controller.Prepare(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		return nil, err
	}
	if err := local.BumpEpoch(2); err != nil {
		return nil, err
	}
	if err := controller.SyncEpoch(regionA, 2); err != nil {
		return nil, err
	}
	_, deliverErr := controller.Deliver(plan, local)
	checks := []checkResult{
		check("rejected_epoch", errorIs(deliverErr, regionalplan.ErrEpochMismatch), 1),
		check("compensated", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 2),
		check("quota_restored", balance(controller, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceCards), 2),
		check("compensation_verified", boolValue(balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards) == 2 && balance(controller, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceCards) == 2), 1),
		check("reconcile_clean", int64(len(controller.Reconcile(local))), 0),
	}
	next, err := controller.Prepare(regionA, tenantA, "res-2", 1, 1024, 2, 2, 1200)
	if err != nil {
		return nil, err
	}
	_, err = controller.Deliver(next, local)
	checks = append(checks,
		check("next_plan_accepted", errorNil(err), 1),
		check("reconcile_after_next", int64(len(controller.Reconcile(local))), 0),
	)
	return checks, nil
}

func runStalePlan() ([]checkResult, error) {
	controller, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	if _, err := local.Apply(regionalplan.Plan{
		ID: "plan-other", Region: regionA, ReservationID: "res-other", Tenant: tenantA,
		Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 2, AtMillis: 1050,
	}); err != nil {
		return nil, err
	}
	plan, err := controller.Prepare(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		return nil, err
	}
	_, deliverErr := controller.Deliver(plan, local)
	return []checkResult{
		check("rejected_plan", errorIs(deliverErr, regionalplan.ErrStalePlan), 1),
		check("compensated", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 2),
		check("quota_restored", balance(controller, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceCards), 2),
		check("only_other_local_lease", int64(len(local.Leases())), 1),
	}, nil
}

func runInsufficientLocal() ([]checkResult, error) {
	controller := regionalplan.NewController()
	if err := controller.OpenRegion(regionA, 2, 4096, 1000); err != nil {
		return nil, err
	}
	if err := controller.SetQuota(tenantA, 2, 4096, 1000); err != nil {
		return nil, err
	}
	local, err := regionalplan.NewLocalAuthority(regionA, 1, 4096, 1)
	if err != nil {
		return nil, err
	}
	plan, err := controller.Prepare(regionA, tenantA, "res-1", 2, 1024, 1, 1, 1100)
	if err != nil {
		return nil, err
	}
	_, deliverErr := controller.Deliver(plan, local)
	return []checkResult{
		check("rejected_capacity", errorIs(deliverErr, regionalplan.ErrInsufficientCapacity), 1),
		check("compensated", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 2),
		check("quota_restored", balance(controller, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceCards), 2),
		check("no_local_lease", int64(len(local.Leases())), 0),
		check("reconcile_clean", int64(len(controller.Reconcile(local))), 0),
	}, nil
}

func runLostResult() ([]checkResult, error) {
	controller, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	plan, err := controller.Prepare(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		return nil, err
	}
	if _, err := local.Apply(plan); err != nil {
		return nil, err
	}
	diffsBefore := controller.Reconcile(local)
	checks := []checkResult{
		check("unexpected_local_before", diffCount(diffsBefore, "unexpected_local_lease"), 1),
		check("inuse_gap_before", diffCount(diffsBefore, "inuse_balance_mismatch"), 2),
	}
	result, err := controller.Deliver(plan, local)
	checks = append(checks,
		check("retry_deliver_accepted", errorNil(err), 1),
		check("single_local_lease", boolValue(len(local.Leases()) == 1 && len(result.LeaseID) > 0), 1),
		check("inuse_settled", balance(controller, capacityledger.InUseAccount(regionA, tenantA), capacityledger.ResourceCards), 1),
		check("converged", boolValue(len(controller.Reconcile(local)) == 0), 1),
	)
	return checks, nil
}

func runPartitionedRelease() ([]checkResult, error) {
	controller, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	plan, err := controller.Prepare(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		return nil, err
	}
	result, err := controller.Deliver(plan, local)
	if err != nil {
		return nil, err
	}
	evidence := regionalplan.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1200}
	if _, err := local.Release(result.LeaseID, evidence); err != nil {
		return nil, err
	}
	diffs := controller.Reconcile(local)
	checks := []checkResult{
		check("missing_local_lease", diffCount(diffs, "missing_local_lease"), 1),
		check("inuse_gap", diffCount(diffs, "inuse_balance_mismatch"), 2),
	}
	if _, err := controller.Terminate(local, result.LeaseID, evidence, 1, 1, 1400); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("free_after_terminate", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 2),
		check("quota_after_terminate", balance(controller, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceCards), 2),
		check("converged", boolValue(len(controller.Reconcile(local)) == 0), 1),
	)
	_, replayErr := controller.Terminate(local, result.LeaseID, evidence, 1, 1, 1500)
	checks = append(checks, check("terminate_replay", errorNil(replayErr), 1))
	return checks, nil
}

func runPlanIDOversized() ([]checkResult, error) {
	controller, _, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	revision := controller.Ledger().Ledger().Revision()
	_, prepareErr := controller.Prepare(regionA, tenantA, strings.Repeat("x", 244), 1, 1024, 1, 1, 1100)
	return []checkResult{
		check("rejected", errorIs(prepareErr, regionalplan.ErrInvalidPlan), 1),
		check("ledger_unchanged", boolValue(controller.Ledger().Ledger().Revision() == revision), 1),
		check("free_unchanged", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 2),
	}, nil
}

func runLeaseIDOversized() ([]checkResult, error) {
	controller, _, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	revision := controller.Ledger().Ledger().Revision()
	_, prepareErr := controller.Prepare(regionA, tenantA, strings.Repeat("y", 242), 1, 1024, 1, 1, 1100)
	return []checkResult{
		check("rejected", errorIs(prepareErr, regionalplan.ErrInvalidPlan), 1),
		check("ledger_unchanged", boolValue(controller.Ledger().Ledger().Revision() == revision), 1),
		check("free_unchanged", balance(controller, capacityledger.FreeAccount(regionA), capacityledger.ResourceCards), 2),
	}, nil
}

func runApplyOversizedLease() ([]checkResult, error) {
	_, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	_, applyErr := local.Apply(regionalplan.Plan{
		ID: "plan-valid-id", Region: regionA, ReservationID: strings.Repeat("y", 242),
		Tenant: tenantA, Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 1, AtMillis: 1100,
	})
	return []checkResult{
		check("rejected", errorIs(applyErr, regionalplan.ErrInvalidPlan), 1),
		check("no_local_lease", int64(len(local.Leases())), 0),
	}, nil
}

func runCapacityOverflow() ([]checkResult, error) {
	_, local, err := newControllerAndLocal()
	if err != nil {
		return nil, err
	}
	if _, err := local.Apply(regionalplan.Plan{
		ID: "plan-1", Region: regionA, ReservationID: "res-1", Tenant: tenantA,
		Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 1, AtMillis: 1000,
	}); err != nil {
		return nil, err
	}
	_, overflowErr := local.Apply(regionalplan.Plan{
		ID: "plan-overflow", Region: regionA, ReservationID: "res-overflow", Tenant: tenantA,
		Cards: math.MaxInt64, MemoryMiB: 1, Epoch: 1, PlanVersion: 2, AtMillis: 1100,
	})
	freeCards, freeMemory := local.Free()
	checks := []checkResult{
		check("overflow_rejected", errorIs(overflowErr, regionalplan.ErrInsufficientCapacity), 1),
		check("free_cards_preserved", freeCards, 1),
		check("free_memory_preserved", freeMemory, 3072),
		check("plan_version_preserved", int64(local.PlanVersion()), 1),
	}
	_, err = local.Apply(regionalplan.Plan{
		ID: "plan-2", Region: regionA, ReservationID: "res-2", Tenant: tenantA,
		Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 2, AtMillis: 1200,
	})
	checks = append(checks, check("next_plan_accepted", errorNil(err), 1))
	return checks, nil
}

func runReleaseEvidenceCopy() ([]checkResult, error) {
	local, err := regionalplan.NewLocalAuthority(regionA, 1, 1024, 1)
	if err != nil {
		return nil, err
	}
	result, err := local.Apply(regionalplan.Plan{
		ID: "plan-1", Region: regionA, ReservationID: "res-1", Tenant: tenantA,
		Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 1, AtMillis: 1000,
	})
	if err != nil {
		return nil, err
	}
	evidence := regionalplan.ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1100}
	released, err := local.Release(result.LeaseID, evidence)
	if err != nil {
		return nil, err
	}
	if released.Evidence == nil {
		return nil, fmt.Errorf("released lease has no evidence")
	}
	released.Evidence.PodGone = false
	released.Evidence.DeviceReleased = false
	replayed, err := local.Release(result.LeaseID, evidence)
	return []checkResult{
		check("replay_after_mutation_accepted", errorNil(err), 1),
		check("replay_evidence_intact", boolValue(replayed.Evidence != nil && replayed.Evidence.PodGone && replayed.Evidence.DeviceReleased), 1),
	}, nil
}

func runReportDeterministic() ([]checkResult, error) {
	local, err := regionalplan.NewLocalAuthority(regionA, 2, 4096, 1)
	if err != nil {
		return nil, err
	}
	plans := []regionalplan.Plan{
		{ID: "plan-a", Region: regionA, ReservationID: "res-a", Tenant: tenantA, Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 1, AtMillis: 1000},
		{ID: "plan-b", Region: regionA, ReservationID: "res-b", Tenant: tenantA, Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 2, AtMillis: 1100},
	}
	for _, plan := range plans {
		if _, err := local.Apply(plan); err != nil {
			return nil, err
		}
	}
	first := local.Report()
	second := local.Report()
	ordered := len(first.Leases) == 2 &&
		first.Leases[0].ID == "lease:region-a:res-a" &&
		first.Leases[1].ID == "lease:region-a:res-b"
	same := len(first.Leases) == len(second.Leases)
	if same {
		for i := range first.Leases {
			if first.Leases[i] != second.Leases[i] {
				same = false
				break
			}
		}
	}
	return []checkResult{
		check("report_order", boolValue(ordered), 1),
		check("repeat_report_equal", boolValue(same), 1),
		check("epoch_reported", int64(first.Epoch), 1),
	}, nil
}
