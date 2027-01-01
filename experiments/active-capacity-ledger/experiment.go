package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
)

const (
	evidenceClass       = "deterministic_model"
	experimentSeed      = int64(20270101)
	trialsPerScenario   = 3
	scenarioDoubleEntry = "double_entry_conservation"
	scenarioReplay      = "idempotent_replay"
	scenarioFencing     = "region_fencing"
	scenarioQuotaMoves  = "quota_moves"
	scenarioReconcile   = "reconciliation_differences"
	scenarioIdentifiers = "identifier_isolation"

	armOpenRegionQuota        = "open_region_quota"
	armReserveSettleRelease   = "reserve_settle_release"
	armCompensate             = "compensate"
	armReserveReplay          = "reserve_replay"
	armSettleReplay           = "settle_replay"
	armReleaseReplay          = "release_replay"
	armBorrowReplay           = "borrow_replay"
	armReserveAfterSettle     = "reserve_after_settle"
	armReserveAfterCompensate = "reserve_after_compensate"
	armStaleEpoch             = "stale_epoch"
	armStalePlan              = "stale_plan"
	armReplayBeforeFencing    = "replay_before_fencing"
	armCurrentEpochPlan       = "current_epoch_plan"
	armBorrow                 = "borrow"
	armRepay                  = "repay"
	armTransfer               = "transfer"
	armRegionIsolation        = "region_isolation"
	armClean                  = "clean"
	armMissingLease           = "missing_local_lease"
	armUnexpectedLease        = "unexpected_local_lease"
	armPendingOnlyTenant      = "pending_only_tenant"
	armResourceMismatch       = "resource_mismatch"
	armStaleReconcileEpoch    = "stale_epoch_report"
	armSlashRegion            = "slash_region"
	armSlashTenant            = "slash_tenant"
	armSlashReservation       = "slash_reservation"
	armQuotaRegion            = "quota_region_supply"
	armColonKeys              = "colon_composite_keys"

	regionA = "region-a"
	regionB = "region-b"
	tenantA = "tenant-a"
	tenantB = "tenant-b"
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
		{Name: scenarioDoubleEntry, Arms: []armRunner{
			{Name: armOpenRegionQuota, Run: runOpenRegionQuota},
			{Name: armReserveSettleRelease, Run: runReserveSettleRelease},
			{Name: armCompensate, Run: runCompensate},
		}},
		{Name: scenarioReplay, Arms: []armRunner{
			{Name: armReserveReplay, Run: runReserveReplay},
			{Name: armSettleReplay, Run: runSettleReplay},
			{Name: armReleaseReplay, Run: runReleaseReplay},
			{Name: armBorrowReplay, Run: runBorrowReplay},
			{Name: armReserveAfterSettle, Run: runReserveAfterSettle},
			{Name: armReserveAfterCompensate, Run: runReserveAfterCompensate},
		}},
		{Name: scenarioFencing, Arms: []armRunner{
			{Name: armStaleEpoch, Run: runStaleEpoch},
			{Name: armStalePlan, Run: runStalePlan},
			{Name: armReplayBeforeFencing, Run: runReplayBeforeFencing},
			{Name: armCurrentEpochPlan, Run: runCurrentEpochPlan},
		}},
		{Name: scenarioQuotaMoves, Arms: []armRunner{
			{Name: armBorrow, Run: runBorrow},
			{Name: armRepay, Run: runRepay},
			{Name: armTransfer, Run: runTransfer},
			{Name: armRegionIsolation, Run: runRegionIsolation},
		}},
		{Name: scenarioReconcile, Arms: []armRunner{
			{Name: armClean, Run: runReconcileClean},
			{Name: armMissingLease, Run: runReconcileMissingLease},
			{Name: armUnexpectedLease, Run: runReconcileUnexpectedLease},
			{Name: armPendingOnlyTenant, Run: runReconcilePendingOnlyTenant},
			{Name: armResourceMismatch, Run: runReconcileResourceMismatch},
			{Name: armStaleReconcileEpoch, Run: runReconcileStaleEpoch},
		}},
		{Name: scenarioIdentifiers, Arms: []armRunner{
			{Name: armSlashRegion, Run: runSlashRegion},
			{Name: armSlashTenant, Run: runSlashTenant},
			{Name: armSlashReservation, Run: runSlashReservation},
			{Name: armQuotaRegion, Run: runQuotaRegionSupply},
			{Name: armColonKeys, Run: runColonKeys},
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
	fmt.Fprintf(&builder, "runner=experiments/active-capacity-ledger\n")
	fmt.Fprintf(&builder, "evidence_class=%s\n", evidenceClass)
	fmt.Fprintf(&builder, "claim_grade=false\n")
	fmt.Fprintf(&builder, "seed=%d\n", experimentSeed)
	fmt.Fprintf(&builder, "trials_per_scenario=%d\n", trialsPerScenario)
	fmt.Fprintf(&builder, "scenarios=%d\n", len(scenarioRunners()))
	fmt.Fprintf(&builder, "arms=%d\n", countArms())
	fmt.Fprintf(&builder, "rows=%d\n", len(rows))
	fmt.Fprintf(&builder, "checks=%d\n", len(rows))
	fmt.Fprintf(&builder, "failures=%d\n", failures)
	fmt.Fprintf(&builder, "ledger_verify_ok=%d\n", sumMetric(rows, scenarioDoubleEntry, armReserveSettleRelease, "ledger_verify_ok"))
	fmt.Fprintf(&builder, "replay_reported=%d\n", sumMetric(rows, scenarioReplay, armReserveReplay, "replay_reported")+
		sumMetric(rows, scenarioReplay, armSettleReplay, "replay_reported")+
		sumMetric(rows, scenarioReplay, armReleaseReplay, "replay_reported")+
		sumMetric(rows, scenarioReplay, armBorrowReplay, "replay_reported"))
	fmt.Fprintf(&builder, "fenced_rejected=%d\n", sumMetric(rows, scenarioFencing, armStaleEpoch, "rejected_as_fenced"))
	fmt.Fprintf(&builder, "pending_tenant_gap_reported=%d\n", sumMetric(rows, scenarioReconcile, armPendingOnlyTenant, "reserved_gap_reported"))
	fmt.Fprintf(&builder, "quota_region_isolated=%d\n", sumMetric(rows, scenarioIdentifiers, armQuotaRegion, "supply_accounts_distinct"))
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

func diffCount(diffs []capacityledger.Difference, kind string) int64 {
	var count int64
	for _, diff := range diffs {
		if diff.Kind == kind {
			count++
		}
	}
	return count
}

func openBase() (*capacityledger.Coordinator, error) {
	coordinator := capacityledger.NewCoordinator()
	if err := coordinator.OpenRegion(regionA, 4, 8192, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.OpenRegion(regionB, 2, 4096, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota(tenantA, 3, 6144, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota(tenantB, 3, 6144, 1000); err != nil {
		return nil, err
	}
	return coordinator, nil
}

func balance(coordinator *capacityledger.Coordinator, account string, resource capacityledger.Resource) int64 {
	return coordinator.Ledger().Balance(account, resource)
}

func freeCards(coordinator *capacityledger.Coordinator, region string) int64 {
	return balance(coordinator, capacityledger.FreeAccount(region), capacityledger.ResourceCards)
}

func freeMemory(coordinator *capacityledger.Coordinator, region string) int64 {
	return balance(coordinator, capacityledger.FreeAccount(region), capacityledger.ResourceMemoryMiB)
}

func quotaCards(coordinator *capacityledger.Coordinator, tenant string) int64 {
	return balance(coordinator, capacityledger.QuotaAvailableAccount(tenant), capacityledger.ResourceCards)
}

func runOpenRegionQuota() ([]checkResult, error) {
	coordinator := capacityledger.NewCoordinator()
	if err := coordinator.OpenRegion(regionA, 4, 8192, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.OpenRegion(regionB, 2, 4096, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota(tenantA, 3, 6144, 1000); err != nil {
		return nil, err
	}
	return []checkResult{
		check("ledger_verify_ok", errorNil(coordinator.Ledger().Verify()), 1),
		check("free_region_a_cards", freeCards(coordinator, regionA), 4),
		check("free_region_a_memory", freeMemory(coordinator, regionA), 8192),
		check("free_region_b_cards", freeCards(coordinator, regionB), 2),
		check("quota_available_cards", quotaCards(coordinator, tenantA), 3),
		check("quota_available_memory", balance(coordinator, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceMemoryMiB), 6144),
		check("supply_region_a_cards", balance(coordinator, capacityledger.SupplyAccount(regionA), capacityledger.ResourceCards), -4),
	}, nil
}

func runReserveSettleRelease() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 2, 3072, 1, 1, 1100); err != nil {
		return nil, err
	}
	checks := []checkResult{
		check("free_after_reserve", freeCards(coordinator, regionA), 2),
		check("reserved_cards", balance(coordinator, capacityledger.ReservedAccount(regionA, tenantA), capacityledger.ResourceCards), 2),
		check("reserved_memory", balance(coordinator, capacityledger.ReservedAccount(regionA, tenantA), capacityledger.ResourceMemoryMiB), 3072),
		check("quota_available_after_reserve", quotaCards(coordinator, tenantA), 1),
		check("quota_reserved_after_reserve", balance(coordinator, capacityledger.QuotaReservedAccount(tenantA), capacityledger.ResourceCards), 2),
	}
	if _, err := coordinator.Settle(regionA, "res-1", "lease-1", 1, 1, 1200); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("inuse_cards", balance(coordinator, capacityledger.InUseAccount(regionA, tenantA), capacityledger.ResourceCards), 2),
		check("reserved_after_settle", balance(coordinator, capacityledger.ReservedAccount(regionA, tenantA), capacityledger.ResourceCards), 0),
		check("quota_inuse_after_settle", balance(coordinator, capacityledger.QuotaInUseAccount(tenantA), capacityledger.ResourceCards), 2),
	)
	if _, err := coordinator.Release(regionA, "lease-1", 1, 1, 1300); err != nil {
		return nil, err
	}
	checks = append(checks,
		check("free_after_release", freeCards(coordinator, regionA), 4),
		check("inuse_after_release", balance(coordinator, capacityledger.InUseAccount(regionA, tenantA), capacityledger.ResourceCards), 0),
		check("quota_available_after_release", quotaCards(coordinator, tenantA), 3),
		check("quota_inuse_after_release", balance(coordinator, capacityledger.QuotaInUseAccount(tenantA), capacityledger.ResourceCards), 0),
		check("ledger_verify_ok", errorNil(coordinator.Ledger().Verify()), 1),
	)
	return checks, nil
}

func runCompensate() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-2", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Compensate(regionA, "res-2", 1, 1, 1200); err != nil {
		return nil, err
	}
	return []checkResult{
		check("free_after_compensate", freeCards(coordinator, regionA), 4),
		check("reserved_after_compensate", balance(coordinator, capacityledger.ReservedAccount(regionA, tenantA), capacityledger.ResourceCards), 0),
		check("quota_available_after_compensate", quotaCards(coordinator, tenantA), 3),
		check("quota_reserved_after_compensate", balance(coordinator, capacityledger.QuotaReservedAccount(tenantA), capacityledger.ResourceCards), 0),
		check("ledger_verify_ok", errorNil(coordinator.Ledger().Verify()), 1),
	}, nil
}

func runReserveReplay() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	revision := coordinator.Ledger().Revision()
	replayed, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1200)
	checks := []checkResult{
		check("replay_accepted", errorNil(err), 1),
		check("replay_reported", boolValue(replayed), 1),
		check("revision_unchanged", boolValue(coordinator.Ledger().Revision() == revision), 1),
		check("free_after_replay", freeCards(coordinator, regionA), 3),
	}
	_, conflictErr := coordinator.Reserve(regionA, tenantA, "res-1", 2, 1024, 1, 1, 1300)
	checks = append(checks, check("payload_conflict_rejected", errorIs(conflictErr, capacityledger.ErrInvalidReservationState), 1))
	return checks, nil
}

func runSettleReplay() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Settle(regionA, "res-1", "lease-1", 1, 1, 1200); err != nil {
		return nil, err
	}
	revision := coordinator.Ledger().Revision()
	replayed, err := coordinator.Settle(regionA, "res-1", "lease-1", 1, 1, 1300)
	checks := []checkResult{
		check("replay_accepted", errorNil(err), 1),
		check("replay_reported", boolValue(replayed), 1),
		check("revision_unchanged", boolValue(coordinator.Ledger().Revision() == revision), 1),
		check("inuse_cards", balance(coordinator, capacityledger.InUseAccount(regionA, tenantA), capacityledger.ResourceCards), 1),
	}
	_, mismatchErr := coordinator.Settle(regionA, "res-1", "lease-2", 1, 1, 1300)
	checks = append(checks, check("different_lease_rejected", errorIs(mismatchErr, capacityledger.ErrInvalidReservationState), 1))
	return checks, nil
}

func runReleaseReplay() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Settle(regionA, "res-1", "lease-1", 1, 1, 1200); err != nil {
		return nil, err
	}
	if _, err := coordinator.Release(regionA, "lease-1", 1, 1, 1300); err != nil {
		return nil, err
	}
	revision := coordinator.Ledger().Revision()
	replayed, err := coordinator.Release(regionA, "lease-1", 1, 1, 1400)
	return []checkResult{
		check("replay_accepted", errorNil(err), 1),
		check("replay_reported", boolValue(replayed), 1),
		check("revision_unchanged", boolValue(coordinator.Ledger().Revision() == revision), 1),
		check("free_after_replay", freeCards(coordinator, regionA), 4),
	}, nil
}

func runBorrowReplay() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Borrow("loan-1", tenantB, tenantA, 1, 1024, 1100); err != nil {
		return nil, err
	}
	revision := coordinator.Ledger().Revision()
	replayed, err := coordinator.Borrow("loan-1", tenantB, tenantA, 1, 1024, 1200)
	checks := []checkResult{
		check("replay_accepted", errorNil(err), 1),
		check("replay_reported", boolValue(replayed), 1),
		check("revision_unchanged", boolValue(coordinator.Ledger().Revision() == revision), 1),
		check("borrower_quota", quotaCards(coordinator, tenantA), 4),
		check("lender_quota", quotaCards(coordinator, tenantB), 2),
	}
	_, conflictErr := coordinator.Borrow("loan-1", tenantB, tenantA, 2, 1024, 1300)
	checks = append(checks, check("payload_conflict_rejected", errorIs(conflictErr, capacityledger.ErrIdempotencyConflict), 1))
	return checks, nil
}

func runReserveAfterSettle() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Settle(regionA, "res-1", "lease-1", 1, 1, 1200); err != nil {
		return nil, err
	}
	revision := coordinator.Ledger().Revision()
	replayed, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1300)
	_, settleErr := coordinator.Settle(regionA, "res-1", "lease-other", 1, 1, 1400)
	return []checkResult{
		check("replay_accepted", errorNil(err), 1),
		check("replay_reported", boolValue(replayed), 1),
		check("revision_unchanged", boolValue(coordinator.Ledger().Revision() == revision), 1),
		check("settled_state_kept", errorIs(settleErr, capacityledger.ErrInvalidReservationState), 1),
	}, nil
}

func runReserveAfterCompensate() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Compensate(regionA, "res-1", 1, 1, 1200); err != nil {
		return nil, err
	}
	revision := coordinator.Ledger().Revision()
	replayed, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1300)
	_, settleErr := coordinator.Settle(regionA, "res-1", "lease-1", 1, 1, 1400)
	return []checkResult{
		check("replay_accepted", errorNil(err), 1),
		check("replay_reported", boolValue(replayed), 1),
		check("revision_unchanged", boolValue(coordinator.Ledger().Revision() == revision), 1),
		check("compensated_state_kept", errorIs(settleErr, capacityledger.ErrInvalidReservationState), 1),
	}, nil
}

func runStaleEpoch() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if err := coordinator.Ledger().AdvanceRegionEpoch(regionA, 2); err != nil {
		return nil, err
	}
	_, err = coordinator.Reserve(regionA, tenantA, "res-2", 1, 1024, 1, 1, 1200)
	return []checkResult{
		check("rejected_as_fenced", errorIs(err, capacityledger.ErrFenced), 1),
		check("free_unchanged", freeCards(coordinator, regionA), 4),
	}, nil
}

func runStalePlan() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if err := coordinator.Ledger().AdvancePlanVersion(regionA, 3); err != nil {
		return nil, err
	}
	_, staleErr := coordinator.Reserve(regionA, tenantA, "res-2", 1, 1024, 1, 2, 1200)
	_, currentErr := coordinator.Reserve(regionA, tenantA, "res-3", 1, 1024, 1, 3, 1300)
	return []checkResult{
		check("stale_plan_rejected", errorIs(staleErr, capacityledger.ErrStalePlan), 1),
		check("current_plan_accepted", errorNil(currentErr), 1),
		check("free_after_accept", freeCards(coordinator, regionA), 3),
	}, nil
}

func runReplayBeforeFencing() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	if err := coordinator.Ledger().AdvanceRegionEpoch(regionA, 2); err != nil {
		return nil, err
	}
	revision := coordinator.Ledger().Revision()
	replayed, err := coordinator.Reserve(regionA, tenantA, "res-1", 1, 1024, 1, 1, 1200)
	return []checkResult{
		check("replay_accepted_before_fencing", errorNil(err), 1),
		check("replay_reported", boolValue(replayed), 1),
		check("revision_unchanged", boolValue(coordinator.Ledger().Revision() == revision), 1),
	}, nil
}

func runCurrentEpochPlan() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if err := coordinator.Ledger().AdvanceRegionEpoch(regionA, 2); err != nil {
		return nil, err
	}
	if err := coordinator.Ledger().AdvancePlanVersion(regionA, 2); err != nil {
		return nil, err
	}
	_, err = coordinator.Reserve(regionA, tenantA, "res-4", 1, 1024, 2, 2, 1200)
	return []checkResult{
		check("current_fencing_accepted", errorNil(err), 1),
		check("free_after_reserve", freeCards(coordinator, regionA), 3),
	}, nil
}

func runBorrow() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Borrow("loan-1", tenantB, tenantA, 1, 1024, 1100); err != nil {
		return nil, err
	}
	return []checkResult{
		check("borrower_quota", quotaCards(coordinator, tenantA), 4),
		check("lender_quota", quotaCards(coordinator, tenantB), 2),
		check("borrower_memory", balance(coordinator, capacityledger.QuotaAvailableAccount(tenantA), capacityledger.ResourceMemoryMiB), 7168),
	}, nil
}

func runRepay() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Borrow("loan-1", tenantB, tenantA, 1, 1024, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Repay("loan-1-repay", tenantA, tenantB, 1, 1024, 1200); err != nil {
		return nil, err
	}
	return []checkResult{
		check("borrower_quota", quotaCards(coordinator, tenantA), 3),
		check("lender_quota", quotaCards(coordinator, tenantB), 3),
	}, nil
}

func runTransfer() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Transfer("transfer-1", tenantB, tenantA, 1, 1024, 1100); err != nil {
		return nil, err
	}
	return []checkResult{
		check("recipient_quota", quotaCards(coordinator, tenantA), 4),
		check("sender_quota", quotaCards(coordinator, tenantB), 2),
	}, nil
}

func runRegionIsolation() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionB, tenantA, "res-b1", 2, 4096, 1, 1, 1100); err != nil {
		return nil, err
	}
	_, err = coordinator.Reserve(regionA, tenantA, "res-a1", 2, 2048, 1, 1, 1200)
	return []checkResult{
		check("free_region_b", freeCards(coordinator, regionB), 0),
		check("free_region_a_unchanged", freeCards(coordinator, regionA), 4),
		check("quota_limited", errorIs(err, capacityledger.ErrInsufficientBalance), 1),
	}, nil
}

func reconciledCoordinator() (*capacityledger.Coordinator, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantA, "res-1", 2, 3072, 1, 1, 1100); err != nil {
		return nil, err
	}
	if _, err := coordinator.Settle(regionA, "res-1", "lease-1", 1, 1, 1200); err != nil {
		return nil, err
	}
	return coordinator, nil
}

func runReconcileClean() ([]checkResult, error) {
	coordinator, err := reconciledCoordinator()
	if err != nil {
		return nil, err
	}
	report := capacityledger.RegionReportFor(regionA, 1, capacityledger.LeaseObservation{
		ID: "lease-1", Tenant: tenantA, Cards: 2, MemoryMiB: 3072, State: "active",
	})
	return []checkResult{check("difference_count", int64(len(coordinator.Reconcile(report))), 0)}, nil
}

func runReconcileMissingLease() ([]checkResult, error) {
	coordinator, err := reconciledCoordinator()
	if err != nil {
		return nil, err
	}
	diffs := coordinator.Reconcile(capacityledger.RegionReportFor(regionA, 1))
	return []checkResult{
		check("missing_local_lease", diffCount(diffs, "missing_local_lease"), 1),
		check("inuse_balance_mismatch", diffCount(diffs, "inuse_balance_mismatch"), 2),
	}, nil
}

func runReconcileUnexpectedLease() ([]checkResult, error) {
	coordinator, err := reconciledCoordinator()
	if err != nil {
		return nil, err
	}
	report := capacityledger.RegionReportFor(regionA, 1,
		capacityledger.LeaseObservation{ID: "lease-1", Tenant: tenantA, Cards: 2, MemoryMiB: 3072, State: "active"},
		capacityledger.LeaseObservation{ID: "lease-extra", Tenant: tenantA, Cards: 1, MemoryMiB: 512, State: "active"},
	)
	return []checkResult{check("unexpected_local_lease", diffCount(coordinator.Reconcile(report), "unexpected_local_lease"), 1)}, nil
}

func runReconcilePendingOnlyTenant() ([]checkResult, error) {
	coordinator := capacityledger.NewCoordinator()
	if err := coordinator.OpenRegion(regionA, 4, 8192, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota(tenantB, 2, 3072, 1000); err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve(regionA, tenantB, "res-1", 2, 3072, 1, 1, 1100); err != nil {
		return nil, err
	}
	diffs := coordinator.Reconcile(capacityledger.RegionReportFor(regionA, 1))
	return []checkResult{check("reserved_gap_reported", diffCount(diffs, "reserved_balance_mismatch"), 2)}, nil
}

func runReconcileResourceMismatch() ([]checkResult, error) {
	coordinator, err := reconciledCoordinator()
	if err != nil {
		return nil, err
	}
	report := capacityledger.RegionReportFor(regionA, 1, capacityledger.LeaseObservation{
		ID: "lease-1", Tenant: tenantA, Cards: 1, MemoryMiB: 1024, State: "active",
	})
	diffs := coordinator.Reconcile(report)
	return []checkResult{
		check("lease_cards_mismatch", diffCount(diffs, "lease_cards_mismatch"), 1),
		check("lease_memory_mismatch", diffCount(diffs, "lease_memory_mismatch"), 1),
		check("inuse_balance_mismatch", diffCount(diffs, "inuse_balance_mismatch"), 2),
	}, nil
}

func runReconcileStaleEpoch() ([]checkResult, error) {
	coordinator, err := reconciledCoordinator()
	if err != nil {
		return nil, err
	}
	diffs := coordinator.Reconcile(capacityledger.RegionReportFor(regionA, 0))
	return []checkResult{
		check("difference_count", int64(len(diffs)), 1),
		check("stale_epoch", diffCount(diffs, "stale_epoch"), 1),
	}, nil
}

func runSlashRegion() ([]checkResult, error) {
	coordinator := capacityledger.NewCoordinator()
	err := coordinator.OpenRegion("region/a", 1, 1024, 1000)
	return []checkResult{check("rejected", errorIs(err, capacityledger.ErrInvalidTransaction), 1)}, nil
}

func runSlashTenant() ([]checkResult, error) {
	coordinator := capacityledger.NewCoordinator()
	err := coordinator.SetQuota("tenant/a", 1, 1024, 1000)
	return []checkResult{check("rejected", errorIs(err, capacityledger.ErrInvalidTransaction), 1)}, nil
}

func runSlashReservation() ([]checkResult, error) {
	coordinator, err := openBase()
	if err != nil {
		return nil, err
	}
	_, err = coordinator.Reserve(regionA, tenantA, "res/1", 1, 1024, 1, 1, 1100)
	return []checkResult{check("rejected", errorIs(err, capacityledger.ErrInvalidTransaction), 1)}, nil
}

func runQuotaRegionSupply() ([]checkResult, error) {
	coordinator := capacityledger.NewCoordinator()
	if err := coordinator.OpenRegion("quota", 1, 1024, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota(tenantA, 1, 1024, 1000); err != nil {
		return nil, err
	}
	if _, err := coordinator.Reserve("quota", tenantA, "res-1", 1, 1024, 1, 1, 1100); err != nil {
		return nil, err
	}
	return []checkResult{
		check("supply_accounts_distinct", boolValue(capacityledger.SupplyAccount("quota") != capacityledger.QuotaSupplyAccount()), 1),
		check("region_supply_cards", balance(coordinator, capacityledger.SupplyAccount("quota"), capacityledger.ResourceCards), -1),
		check("quota_supply_cards", balance(coordinator, capacityledger.QuotaSupplyAccount(), capacityledger.ResourceCards), -1),
		check("region_reserved_cards", balance(coordinator, capacityledger.ReservedAccount("quota", tenantA), capacityledger.ResourceCards), 1),
		check("ledger_verify_ok", errorNil(coordinator.Ledger().Verify()), 1),
	}, nil
}

func runColonKeys() ([]checkResult, error) {
	coordinator := capacityledger.NewCoordinator()
	if err := coordinator.OpenRegion("a:b", 1, 1024, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.OpenRegion("a", 1, 1024, 1000); err != nil {
		return nil, err
	}
	if err := coordinator.SetQuota(tenantA, 2, 2048, 1000); err != nil {
		return nil, err
	}
	_, firstErr := coordinator.Reserve("a:b", tenantA, "c", 1, 1024, 1, 1, 1100)
	_, secondErr := coordinator.Reserve("a", tenantA, "b:c", 1, 1024, 1, 1, 1100)
	return []checkResult{
		check("first_reserve_accepted", errorNil(firstErr), 1),
		check("second_reserve_accepted", errorNil(secondErr), 1),
		check("region_a_b_reserved", balance(coordinator, capacityledger.ReservedAccount("a:b", tenantA), capacityledger.ResourceCards), 1),
		check("region_a_reserved", balance(coordinator, capacityledger.ReservedAccount("a", tenantA), capacityledger.ResourceCards), 1),
		check("ledger_verify_ok", errorNil(coordinator.Ledger().Verify()), 1),
	}, nil
}
