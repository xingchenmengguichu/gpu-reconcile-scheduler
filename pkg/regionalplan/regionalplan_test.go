package regionalplan

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
)

func newTestControllerAndLocal(t *testing.T, ledgerCards, localCards int64) (*Controller, *LocalAuthority) {
	t.Helper()
	controller := NewController()
	if err := controller.OpenRegion("region-a", ledgerCards, 4096, 1000); err != nil {
		t.Fatal(err)
	}
	if err := controller.SetQuota("tenant-a", ledgerCards, 4096, 1000); err != nil {
		t.Fatal(err)
	}
	local, err := NewLocalAuthority("region-a", localCards, 4096, 1)
	if err != nil {
		t.Fatal(err)
	}
	return controller, local
}

func ledgerBalance(controller *Controller, account string, resource capacityledger.Resource) int64 {
	return controller.Ledger().Ledger().Balance(account, resource)
}

func TestPrepareDeliverSettleReconcileAndTerminate(t *testing.T) {
	controller, local := newTestControllerAndLocal(t, 2, 2)
	plan, err := controller.Prepare("region-a", "tenant-a", "res-1", 1, 2048, 1, 1, 1100)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if plan.ID != "plan:region-a:res-1" {
		t.Fatalf("plan id = %q", plan.ID)
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 1 {
		t.Fatalf("free after prepare = %d, want 1", got)
	}
	result, err := controller.Deliver(plan, local)
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if result.LeaseID != "lease:region-a:res-1" || result.ReservationID != "res-1" {
		t.Fatalf("result = %+v", result)
	}
	if got := ledgerBalance(controller, capacityledger.InUseAccount("region-a", "tenant-a"), capacityledger.ResourceCards); got != 1 {
		t.Fatalf("in-use cards = %d, want 1", got)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after delivery = %+v", diffs)
	}
	// Replaying delivery must not duplicate the local lease or ledger entry.
	replayed, err := controller.Deliver(plan, local)
	if err != nil || replayed != result {
		t.Fatalf("replayed = %+v err=%v", replayed, err)
	}
	if len(local.Leases()) != 1 {
		t.Fatalf("local leases = %+v, want 1", local.Leases())
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 1 {
		t.Fatalf("free after replay = %d, want 1", got)
	}

	evidence := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1300}
	record, err := controller.Terminate(local, result.LeaseID, evidence, 1, 1, 1400)
	if err != nil {
		t.Fatalf("Terminate: %v", err)
	}
	if record.State != "released" || record.Evidence == nil || !record.Evidence.DeviceReleased {
		t.Fatalf("released record = %+v", record)
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("free after terminate = %d, want 2", got)
	}
	if got := ledgerBalance(controller, capacityledger.QuotaAvailableAccount("tenant-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("quota available after terminate = %d, want 2", got)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after terminate = %+v", diffs)
	}
	if _, err := controller.Terminate(local, result.LeaseID, evidence, 1, 1, 1500); err != nil {
		t.Fatalf("idempotent Terminate: %v", err)
	}
	other := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1350}
	if _, err := controller.Terminate(local, result.LeaseID, other, 1, 1, 1500); !errors.Is(err, ErrEvidenceConflict) {
		t.Fatalf("conflicting evidence error = %v", err)
	}
}

func TestPrepareDuplicateAndPlanConflict(t *testing.T) {
	controller, local := newTestControllerAndLocal(t, 2, 2)
	plan, err := controller.Prepare("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	again, err := controller.Prepare("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1200)
	if err != nil {
		t.Fatalf("Prepare replay: %v", err)
	}
	if again.ID != plan.ID || again.Cards != plan.Cards || again.PlanVersion != plan.PlanVersion {
		t.Fatalf("replayed plan = %+v, want %+v", again, plan)
	}
	if _, err := controller.Prepare("region-a", "tenant-a", "res-1", 2, 1024, 1, 1, 1300); err == nil {
		t.Fatal("Prepare allowed reused reservation id with different payload")
	}
	if _, err := controller.Deliver(plan, local); err != nil {
		t.Fatal(err)
	}
	conflict := plan
	conflict.Cards = 2
	if _, err := local.Apply(conflict); !errors.Is(err, ErrPlanConflict) {
		t.Fatalf("plan conflict error = %v", err)
	}
	otherRegion := plan
	otherRegion.Region = "region-b"
	if _, err := controller.Deliver(otherRegion, local); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("region mismatch error = %v", err)
	}
}

func TestStaleEpochRejectionCompensationAndSyncRecovery(t *testing.T) {
	controller, local := newTestControllerAndLocal(t, 2, 2)
	plan, err := controller.Prepare("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if err := local.BumpEpoch(2); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Deliver(plan, local); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("stale epoch delivery error = %v", err)
	}
	if len(local.Leases()) != 0 {
		t.Fatalf("stale plan created local leases: %+v", local.Leases())
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("free after compensated rejection = %d, want 2", got)
	}
	if got := ledgerBalance(controller, capacityledger.QuotaAvailableAccount("tenant-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("quota after compensated rejection = %d, want 2", got)
	}
	diffs := controller.Reconcile(local)
	if len(diffs) != 1 || diffs[0].Kind != "stale_epoch" {
		t.Fatalf("stale epoch reconcile = %+v", diffs)
	}
	if err := controller.SyncEpoch("region-a", 2); err != nil {
		t.Fatalf("SyncEpoch: %v", err)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after sync = %+v", diffs)
	}
	if err := controller.SyncEpoch("region-a", 1); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("older SyncEpoch error = %v", err)
	}
	if _, err := controller.Prepare("region-a", "tenant-a", "stale-epoch", 1, 1024, 1, 2, 1300); err == nil {
		t.Fatal("Prepare accepted stale ledger epoch")
	}
	next, err := controller.Prepare("region-a", "tenant-a", "res-2", 1, 1024, 2, 2, 1400)
	if err != nil {
		t.Fatalf("Prepare at synced epoch: %v", err)
	}
	if _, err := controller.Deliver(next, local); err != nil {
		t.Fatalf("Deliver at synced epoch: %v", err)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after recovered delivery = %+v", diffs)
	}
	if _, err := controller.Prepare("region-a", "tenant-a", "stale-plan", 1, 1024, 2, 1, 1500); !errors.Is(err, capacityledger.ErrStalePlan) {
		t.Fatalf("Prepare accepted stale plan version: %v", err)
	}
}

func TestInsufficientLocalCapacityCompensatesLedger(t *testing.T) {
	controller, local := newTestControllerAndLocal(t, 2, 1)
	plan, err := controller.Prepare("region-a", "tenant-a", "res-1", 2, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Deliver(plan, local); !errors.Is(err, ErrInsufficientCapacity) {
		t.Fatalf("local capacity error = %v", err)
	}
	if len(local.Leases()) != 0 {
		t.Fatalf("rejected plan created leases: %+v", local.Leases())
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("free after compensation = %d, want 2", got)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after compensation = %+v", diffs)
	}
	next, err := controller.Prepare("region-a", "tenant-a", "res-2", 1, 1024, 1, 2, 1300)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Deliver(next, local); err != nil {
		t.Fatalf("Deliver after compensation: %v", err)
	}
}

func TestLostResultRetryAndPartitionedReleaseConverge(t *testing.T) {
	controller, local := newTestControllerAndLocal(t, 2, 2)
	plan, err := controller.Prepare("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	// Local authority applied the plan but the result was lost before the
	// controller settled the ledger. Reconciliation must expose the gap.
	if _, err := local.Apply(plan); err != nil {
		t.Fatal(err)
	}
	if got := ledgerBalance(controller, capacityledger.InUseAccount("region-a", "tenant-a"), capacityledger.ResourceCards); got != 0 {
		t.Fatalf("in-use before settlement = %d, want 0", got)
	}
	diffs := controller.Reconcile(local)
	if !hasDiff(diffs, "unexpected_local_lease") || !hasDiff(diffs, "inuse_balance_mismatch") {
		t.Fatalf("commit-uncertain reconcile diffs = %+v", diffs)
	}
	result, err := controller.Deliver(plan, local)
	if err != nil {
		t.Fatalf("Deliver retry after lost result: %v", err)
	}
	if len(local.Leases()) != 1 {
		t.Fatalf("leases after retry = %+v", local.Leases())
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after settle retry = %+v", diffs)
	}

	// Local region released with evidence while the controller was
	// partitioned; the ledger still holds in-use capacity until retry.
	evidence := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1400}
	if _, err := local.Release(result.LeaseID, evidence); err != nil {
		t.Fatalf("local release during partition: %v", err)
	}
	diffs = controller.Reconcile(local)
	if !hasDiff(diffs, "missing_local_lease") || !hasDiff(diffs, "inuse_balance_mismatch") {
		t.Fatalf("partitioned release reconcile diffs = %+v", diffs)
	}
	if _, err := controller.Terminate(local, result.LeaseID, evidence, 1, 1, 1500); err != nil {
		t.Fatalf("Terminate retry after partition: %v", err)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after release retry = %+v", diffs)
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("free after converged release = %d, want 2", got)
	}
}

func TestLocalAuthorityRejectsInvalidPlansAndEvidence(t *testing.T) {
	if _, err := NewLocalAuthority("", 1, 1, 1); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("empty region error = %v", err)
	}
	if _, err := NewLocalAuthority("region-a", 0, 0, 1); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("zero capacity error = %v", err)
	}
	local, err := NewLocalAuthority("region-a", 1, 1024, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := local.BumpEpoch(1); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("non-increasing epoch error = %v", err)
	}
	plan := Plan{
		ID: "plan-1", Region: "region-a", ReservationID: "res-1", Tenant: "tenant-a",
		Cards: 1, MemoryMiB: 512, Epoch: 1, PlanVersion: 1, AtMillis: 1000,
	}
	if _, err := local.Apply(plan); err != nil {
		t.Fatal(err)
	}
	// Replaying the same plan after an epoch bump is still idempotent.
	if err := local.BumpEpoch(2); err != nil {
		t.Fatal(err)
	}
	if result, err := local.Apply(plan); err != nil || result.LeaseID == "" {
		t.Fatalf("idempotent Apply after epoch bump = %+v err=%v", result, err)
	}
	if _, err := local.Release("missing", ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1100}); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("unknown lease release error = %v", err)
	}
	if _, err := local.Release("lease:region-a:res-1", ReleaseEvidence{PodGone: true, DeviceReleased: false, ObservedAtMillis: 1100}); !errors.Is(err, ErrEvidenceRequired) {
		t.Fatalf("incomplete evidence error = %v", err)
	}
	if _, err := controllerNilDeliver(plan, nil); err == nil {
		t.Fatal("Deliver with nil local succeeded")
	}
}

func controllerNilDeliver(plan Plan, local *LocalAuthority) (PlanResult, error) {
	controller := NewController()
	return controller.Deliver(plan, local)
}

func TestStalePlanAfterEpochSyncCompensatesAtCurrentFencing(t *testing.T) {
	controller, local := newTestControllerAndLocal(t, 2, 2)
	plan, err := controller.Prepare("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if err := local.BumpEpoch(2); err != nil {
		t.Fatal(err)
	}
	if err := controller.SyncEpoch("region-a", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Deliver(plan, local); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("stale plan after epoch sync error = %v", err)
	}
	if len(local.Leases()) != 0 {
		t.Fatalf("stale plan created leases: %+v", local.Leases())
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("free after epoch-sync compensation = %d, want 2", got)
	}
	if got := ledgerBalance(controller, capacityledger.QuotaAvailableAccount("tenant-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("quota after epoch-sync compensation = %d, want 2", got)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after epoch-sync compensation = %+v", diffs)
	}
	next, err := controller.Prepare("region-a", "tenant-a", "res-2", 1, 1024, 2, 2, 1200)
	if err != nil {
		t.Fatalf("Prepare after compensation: %v", err)
	}
	if _, err := controller.Deliver(next, local); err != nil {
		t.Fatalf("Deliver after compensation: %v", err)
	}
	if diffs := controller.Reconcile(local); len(diffs) != 0 {
		t.Fatalf("reconcile after new delivery = %+v", diffs)
	}
}

func TestPrepareRejectsOversizedDerivedIdentifiers(t *testing.T) {
	controller, local := newTestControllerAndLocal(t, 2, 2)
	beforeRevision := controller.Ledger().Ledger().Revision()
	for name, reservationID := range map[string]string{
		"plan id":  strings.Repeat("x", 244),
		"lease id": strings.Repeat("y", 242),
	} {
		if _, err := controller.Prepare("region-a", "tenant-a", reservationID, 1, 1024, 1, 1, 1100); !errors.Is(err, ErrInvalidPlan) {
			t.Fatalf("%s error = %v, want ErrInvalidPlan", name, err)
		}
	}
	if controller.Ledger().Ledger().Revision() != beforeRevision {
		t.Fatal("invalid Prepare mutated ledger")
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("free after rejected Prepare = %d, want 2", got)
	}
	oversizedLease := Plan{
		ID: "plan-valid-id", Region: "region-a", ReservationID: strings.Repeat("y", 242),
		Tenant: "tenant-a", Cards: 1, MemoryMiB: 1024, Epoch: 1, PlanVersion: 1, AtMillis: 1100,
	}
	if _, err := local.Apply(oversizedLease); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("oversized derived lease id error = %v, want ErrInvalidPlan", err)
	}
	if len(local.Leases()) != 0 {
		t.Fatalf("oversized derived lease id created leases: %+v", local.Leases())
	}
}

func TestLocalAuthorityRejectsOverflowCopiesEvidenceAndReportsDeterministically(t *testing.T) {
	local, err := NewLocalAuthority("region-a", 2, 4096, 1)
	if err != nil {
		t.Fatal(err)
	}
	makePlan := func(id, reservationID string, cards, memoryMiB int64, version uint64) Plan {
		return Plan{
			ID: id, Region: "region-a", ReservationID: reservationID, Tenant: "tenant-a",
			Cards: cards, MemoryMiB: memoryMiB, Epoch: 1, PlanVersion: version, AtMillis: 1000,
		}
	}
	first, err := local.Apply(makePlan("plan-1", "res-1", 1, 1024, 1))
	if err != nil {
		t.Fatal(err)
	}
	overflowPlan := makePlan("plan-overflow", "res-overflow", math.MaxInt64, 1, 2)
	if _, err := local.Apply(overflowPlan); !errors.Is(err, ErrInsufficientCapacity) {
		t.Fatalf("overflow plan error = %v, want ErrInsufficientCapacity", err)
	}
	if freeCards, freeMemory := local.Free(); freeCards != 1 || freeMemory != 3072 {
		t.Fatalf("free after overflow rejection = %d/%d, want 1/3072", freeCards, freeMemory)
	}
	if local.PlanVersion() != 1 {
		t.Fatalf("plan version after overflow rejection = %d, want 1", local.PlanVersion())
	}
	second, err := local.Apply(makePlan("plan-2", "res-2", 1, 1024, 2))
	if err != nil {
		t.Fatal(err)
	}
	firstReport := local.Report()
	secondReport := local.Report()
	if len(firstReport.Leases) != 2 || firstReport.Leases[0].ID != first.LeaseID || firstReport.Leases[1].ID != second.LeaseID {
		t.Fatalf("report lease order = %+v", firstReport.Leases)
	}
	if firstReport.Leases[0] != secondReport.Leases[0] || firstReport.Leases[1] != secondReport.Leases[1] {
		t.Fatalf("repeated reports differ: %+v vs %+v", firstReport, secondReport)
	}

	evidence := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1100}
	released, err := local.Release(first.LeaseID, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if released.Evidence == nil {
		t.Fatal("released lease has no evidence")
	}
	released.Evidence.DeviceReleased = false
	released.Evidence.PodGone = false
	replayed, err := local.Release(first.LeaseID, evidence)
	if err != nil || replayed.Evidence == nil || !replayed.Evidence.DeviceReleased || !replayed.Evidence.PodGone {
		t.Fatalf("release replay after caller mutation = %+v err=%v", replayed, err)
	}
}

func hasDiff(diffs []capacityledger.Difference, kind string) bool {
	for _, diff := range diffs {
		if diff.Kind == kind {
			return true
		}
	}
	return false
}
