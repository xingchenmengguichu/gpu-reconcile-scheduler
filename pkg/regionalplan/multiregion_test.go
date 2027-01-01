package regionalplan

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
)

func newMultiRegionSetup(t *testing.T) (*Controller, *LocalAuthority, *LocalAuthority) {
	t.Helper()
	controller := NewController()
	if err := controller.OpenRegion("region-a", 2, 4096, 1000); err != nil {
		t.Fatal(err)
	}
	if err := controller.OpenRegion("region-b", 1, 2048, 1000); err != nil {
		t.Fatal(err)
	}
	if err := controller.SetQuota("tenant-a", 3, 6144, 1000); err != nil {
		t.Fatal(err)
	}
	localA, err := NewLocalAuthority("region-a", 2, 4096, 1)
	if err != nil {
		t.Fatal(err)
	}
	localB, err := NewLocalAuthority("region-b", 1, 2048, 1)
	if err != nil {
		t.Fatal(err)
	}
	return controller, localA, localB
}

func TestMultiRegionIsolationReplayAndPartitionedRelease(t *testing.T) {
	controller, localA, localB := newMultiRegionSetup(t)
	planA, err := controller.Prepare("region-a", "tenant-a", "res-a1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	planB, err := controller.Prepare("region-b", "tenant-a", "res-b1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	resultA, err := controller.Deliver(planA, localA)
	if err != nil {
		t.Fatal(err)
	}
	resultB, err := controller.Deliver(planB, localB)
	if err != nil {
		t.Fatal(err)
	}
	if len(controller.Reconcile(localA)) != 0 || len(controller.Reconcile(localB)) != 0 {
		t.Fatalf("reconcile after delivery: a=%+v b=%+v", controller.Reconcile(localA), controller.Reconcile(localB))
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 1 {
		t.Fatalf("region-a free cards = %d, want 1", got)
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-b"), capacityledger.ResourceCards); got != 0 {
		t.Fatalf("region-b free cards = %d, want 0", got)
	}
	replayA, err := controller.Deliver(planA, localA)
	if err != nil || replayA != resultA {
		t.Fatalf("region-a duplicate delivery = %+v err=%v", replayA, err)
	}
	replayB, err := controller.Deliver(planB, localB)
	if err != nil || replayB != resultB {
		t.Fatalf("region-b duplicate delivery = %+v err=%v", replayB, err)
	}
	if len(localA.Leases()) != 1 || len(localB.Leases()) != 1 {
		t.Fatalf("duplicate delivery leases: a=%+v b=%+v", localA.Leases(), localB.Leases())
	}

	evidence := ReleaseEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1200}
	if _, err := localB.Release(resultB.LeaseID, evidence); err != nil {
		t.Fatal(err)
	}
	diffsB := controller.Reconcile(localB)
	if !hasDiff(diffsB, "missing_local_lease") || !hasDiff(diffsB, "inuse_balance_mismatch") {
		t.Fatalf("partitioned release differences = %+v", diffsB)
	}
	if diffsA := controller.Reconcile(localA); len(diffsA) != 0 {
		t.Fatalf("region-a reconciliation affected by region-b partition: %+v", diffsA)
	}
	if _, err := controller.Terminate(localB, resultB.LeaseID, evidence, 1, 1, 1400); err != nil {
		t.Fatalf("Terminate retry: %v", err)
	}
	if len(controller.Reconcile(localB)) != 0 || len(controller.Reconcile(localA)) != 0 {
		t.Fatalf("reconcile after partitioned release convergence: a=%+v b=%+v",
			controller.Reconcile(localA), controller.Reconcile(localB))
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-b"), capacityledger.ResourceCards); got != 1 {
		t.Fatalf("region-b free after release = %d, want 1", got)
	}
	if got := ledgerBalance(controller, capacityledger.QuotaAvailableAccount("tenant-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("quota available after release = %d, want 2", got)
	}
	if err := controller.Ledger().Ledger().Verify(); err != nil {
		t.Fatalf("ledger verify: %v", err)
	}
}

func TestMultiRegionEpochSyncCompensationIsolation(t *testing.T) {
	controller, localA, localB := newMultiRegionSetup(t)
	planB, err := controller.Prepare("region-b", "tenant-a", "res-b1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if err := localB.BumpEpoch(2); err != nil {
		t.Fatal(err)
	}
	if err := controller.SyncEpoch("region-b", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Deliver(planB, localB); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("stale epoch delivery error = %v", err)
	}
	if len(localB.Leases()) != 0 {
		t.Fatalf("stale epoch plan created leases: %+v", localB.Leases())
	}
	if len(controller.Reconcile(localB)) != 0 || len(controller.Reconcile(localA)) != 0 {
		t.Fatalf("reconcile after sync compensation: a=%+v b=%+v",
			controller.Reconcile(localA), controller.Reconcile(localB))
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-b"), capacityledger.ResourceCards); got != 1 {
		t.Fatalf("region-b free after compensation = %d, want 1", got)
	}
	if got := ledgerBalance(controller, capacityledger.FreeAccount("region-a"), capacityledger.ResourceCards); got != 2 {
		t.Fatalf("region-a free affected by region-b compensation = %d, want 2", got)
	}
	next, err := controller.Prepare("region-b", "tenant-a", "res-b2", 1, 1024, 2, 2, 1200)
	if err != nil {
		t.Fatalf("Prepare after epoch sync: %v", err)
	}
	if _, err := controller.Deliver(next, localB); err != nil {
		t.Fatalf("Deliver after epoch sync: %v", err)
	}
	if len(controller.Reconcile(localA)) != 0 || len(controller.Reconcile(localB)) != 0 {
		t.Fatalf("reconcile after synced delivery: a=%+v b=%+v",
			controller.Reconcile(localA), controller.Reconcile(localB))
	}
}

func TestMultiRegionLostResultReplayIsolation(t *testing.T) {
	controller, localA, localB := newMultiRegionSetup(t)
	planA, err := controller.Prepare("region-a", "tenant-a", "res-a1", 1, 1024, 1, 1, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := localA.Apply(planA); err != nil {
		t.Fatal(err)
	}
	diffsA := controller.Reconcile(localA)
	if !hasDiff(diffsA, "unexpected_local_lease") || !hasDiff(diffsA, "inuse_balance_mismatch") {
		t.Fatalf("lost result differences = %+v", diffsA)
	}
	if diffsB := controller.Reconcile(localB); len(diffsB) != 0 {
		t.Fatalf("region-b reconciliation affected by region-a lost result: %+v", diffsB)
	}
	if _, err := controller.Deliver(planA, localA); err != nil {
		t.Fatalf("Deliver retry after lost result: %v", err)
	}
	if len(controller.Reconcile(localA)) != 0 || len(controller.Reconcile(localB)) != 0 {
		t.Fatalf("reconcile after lost-result settle: a=%+v b=%+v",
			controller.Reconcile(localA), controller.Reconcile(localB))
	}
	if got := ledgerBalance(controller, capacityledger.InUseAccount("region-a", "tenant-a"), capacityledger.ResourceCards); got != 1 {
		t.Fatalf("region-a in-use cards = %d, want 1", got)
	}
	if got := ledgerBalance(controller, capacityledger.InUseAccount("region-b", "tenant-a"), capacityledger.ResourceCards); got != 0 {
		t.Fatalf("region-b in-use cards = %d, want 0", got)
	}
	if err := controller.Ledger().Ledger().Verify(); err != nil {
		t.Fatalf("ledger verify: %v", err)
	}
}
