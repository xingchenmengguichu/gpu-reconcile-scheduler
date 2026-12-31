package capacityledger

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func newTestCoordinator(t *testing.T) *Coordinator {
	t.Helper()
	coordinator := NewCoordinator()
	if err := coordinator.OpenRegion("region-a", 4, 8192, 1000); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.OpenRegion("region-b", 2, 4096, 1000); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.SetQuota("tenant-a", 3, 6144, 1000); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.SetQuota("tenant-b", 3, 6144, 1000); err != nil {
		t.Fatal(err)
	}
	return coordinator
}

func TestCoordinatorReserveSettleReconcileRelease(t *testing.T) {
	coordinator := newTestCoordinator(t)
	ledger := coordinator.Ledger()
	if err := ledger.Verify(); err != nil {
		t.Fatalf("Verify after open: %v", err)
	}
	replayed, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 2, 3072, 1, 1, 1100)
	if err != nil || replayed {
		t.Fatalf("Reserve replayed=%v err=%v", replayed, err)
	}
	if got := ledger.Balance(FreeAccount("region-a"), ResourceCards); got != 2 {
		t.Fatalf("free region-a cards = %d, want 2", got)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-a"), ResourceCards); got != 1 {
		t.Fatalf("quota available = %d, want 1", got)
	}
	// Replaying the same reservation is idempotent.
	if replayed, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 2, 3072, 1, 1, 1200); err != nil || !replayed {
		t.Fatalf("Reserve replay replayed=%v err=%v", replayed, err)
	}
	// A second large reservation is rejected by quota and leaves no state.
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-2", 2, 1024, 1, 1, 1300); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("over-quota Reserve error = %v", err)
	}
	if coordinator.reservationLocked("region-a", "res-2") != nil {
		t.Fatal("failed reservation created coordinator state")
	}
	// A smaller reservation succeeds on the remaining quota.
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-3", 1, 1024, 1, 1, 1400); err != nil {
		t.Fatalf("second Reserve: %v", err)
	}

	if replayed, err := coordinator.Settle("region-a", "res-1", "lease-1", 1, 1, 1500); err != nil || replayed {
		t.Fatalf("Settle replayed=%v err=%v", replayed, err)
	}
	if replayed, err := coordinator.Settle("region-a", "res-1", "lease-1", 1, 1, 1600); err != nil || !replayed {
		t.Fatalf("Settle replay replayed=%v err=%v", replayed, err)
	}
	report := RegionReportFor("region-a", 1,
		LeaseObservation{ID: "lease-1", Tenant: "tenant-a", Cards: 2, MemoryMiB: 3072, State: "active"},
		LeaseObservation{ID: "pending-3", Tenant: "tenant-a", Cards: 1, MemoryMiB: 1024, State: "pending"},
	)
	if diffs := coordinator.Reconcile(report); len(diffs) != 0 {
		t.Fatalf("Reconcile differences = %+v, want none", diffs)
	}
	stale := report
	stale.Epoch = 0
	if diffs := coordinator.Reconcile(stale); len(diffs) != 1 || diffs[0].Kind != "stale_epoch" {
		t.Fatalf("stale epoch diffs = %+v", diffs)
	}

	if replayed, err := coordinator.Release("region-a", "lease-1", 1, 1, 1700); err != nil || replayed {
		t.Fatalf("Release replayed=%v err=%v", replayed, err)
	}
	if replayed, err := coordinator.Release("region-a", "lease-1", 1, 1, 1800); err != nil || !replayed {
		t.Fatalf("Release replay replayed=%v err=%v", replayed, err)
	}
	if got := ledger.Balance(FreeAccount("region-a"), ResourceCards); got != 3 {
		t.Fatalf("free after release = %d, want 3 (res-3 still reserved)", got)
	}
	if got := ledger.Balance(InUseAccount("region-a", "tenant-a"), ResourceCards); got != 0 {
		t.Fatalf("in-use after release = %d, want 0", got)
	}
	if replayed, err := coordinator.Compensate("region-a", "res-3", 1, 1, 1900); err != nil || replayed {
		t.Fatalf("Compensate replayed=%v err=%v", replayed, err)
	}
	if got := ledger.Balance(FreeAccount("region-a"), ResourceCards); got != 4 {
		t.Fatalf("free after compensation = %d, want 4", got)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-a"), ResourceCards); got != 3 {
		t.Fatalf("quota available after compensation = %d, want 3", got)
	}
	if err := ledger.Verify(); err != nil {
		t.Fatalf("Verify after full lifecycle: %v", err)
	}
}

func TestCoordinatorReconcileReportsLedgerAndLocalGaps(t *testing.T) {
	coordinator := newTestCoordinator(t)
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 2, 3072, 1, 1, 1100); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Settle("region-a", "res-1", "lease-1", 1, 1, 1200); err != nil {
		t.Fatal(err)
	}
	missing := RegionReportFor("region-a", 1)
	diffs := coordinator.Reconcile(missing)
	if !hasDifference(diffs, "missing_local_lease", "lease-1") || !hasDifference(diffs, "inuse_balance_mismatch", "") {
		t.Fatalf("missing lease diffs = %+v", diffs)
	}
	unexpected := RegionReportFor("region-a", 1,
		LeaseObservation{ID: "lease-1", Tenant: "tenant-a", Cards: 2, MemoryMiB: 3072, State: "active"},
		LeaseObservation{ID: "lease-extra", Tenant: "tenant-a", Cards: 1, MemoryMiB: 1024, State: "active"},
	)
	diffs = coordinator.Reconcile(unexpected)
	if !hasDifference(diffs, "unexpected_local_lease", "lease-extra") || !hasDifference(diffs, "inuse_balance_mismatch", "") {
		t.Fatalf("unexpected lease diffs = %+v", diffs)
	}
	mismatch := RegionReportFor("region-a", 1,
		LeaseObservation{ID: "lease-1", Tenant: "tenant-a", Cards: 1, MemoryMiB: 2048, State: "active"},
	)
	diffs = coordinator.Reconcile(mismatch)
	for _, kind := range []string{"lease_cards_mismatch", "lease_memory_mismatch", "inuse_balance_mismatch"} {
		if !hasDifference(diffs, kind, "") {
			t.Fatalf("mismatch diffs = %+v, want %s", diffs, kind)
		}
	}
	pendingMismatch := RegionReportFor("region-a", 1,
		LeaseObservation{ID: "lease-1", Tenant: "tenant-a", Cards: 2, MemoryMiB: 3072, State: "active"},
	)
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-2", 1, 1024, 1, 1, 1300); err != nil {
		t.Fatal(err)
	}
	diffs = coordinator.Reconcile(pendingMismatch)
	if !hasDifference(diffs, "reserved_balance_mismatch", "") {
		t.Fatalf("pending mismatch diffs = %+v", diffs)
	}
	if diffs := coordinator.Reconcile(unexpected); !sortedDifferences(diffs) {
		t.Fatalf("differences are not sorted: %+v", diffs)
	}
}

func TestCoordinatorQuotaBorrowTransferAndRegionIsolation(t *testing.T) {
	coordinator := newTestCoordinator(t)
	ledger := coordinator.Ledger()
	// Borrow one card from tenant-b to tenant-a, then use it in region-b and
	// repay after release.
	if replayed, err := coordinator.Borrow("loan-1", "tenant-b", "tenant-a", 1, 1024, 1100); err != nil || replayed {
		t.Fatalf("Borrow replayed=%v err=%v", replayed, err)
	}
	if replayed, err := coordinator.Borrow("loan-1", "tenant-b", "tenant-a", 1, 1024, 1200); err != nil || !replayed {
		t.Fatalf("Borrow replay replayed=%v err=%v", replayed, err)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-a"), ResourceCards); got != 4 {
		t.Fatalf("borrowed quota = %d, want 4", got)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-b"), ResourceCards); got != 2 {
		t.Fatalf("lender quota = %d, want 2", got)
	}
	if _, err := coordinator.Reserve("region-b", "tenant-a", "res-b1", 2, 4096, 1, 1, 1300); err != nil {
		t.Fatalf("reserve in region-b: %v", err)
	}
	if got := ledger.Balance(FreeAccount("region-b"), ResourceCards); got != 0 {
		t.Fatalf("region-b free cards = %d, want 0", got)
	}
	if got := ledger.Balance(FreeAccount("region-a"), ResourceCards); got != 4 {
		t.Fatalf("region-a free cards = %d, want 4", got)
	}
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-a1", 3, 3072, 1, 1, 1400); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("over-quota reserve error = %v", err)
	}
	if replayed, err := coordinator.Repay("loan-1-repay", "tenant-a", "tenant-b", 1, 1024, 1500); err != nil || replayed {
		t.Fatalf("Repay replayed=%v err=%v", replayed, err)
	}
	// Region-b reserved two cards from tenant-a's four, so only two were
	// available before the one-card repayment.
	if got := ledger.Balance(QuotaAvailableAccount("tenant-a"), ResourceCards); got != 1 {
		t.Fatalf("quota after repay = %d, want 1", got)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-b"), ResourceCards); got != 3 {
		t.Fatalf("lender quota after repay = %d, want 3", got)
	}
	if _, err := coordinator.Transfer("transfer-1", "tenant-b", "tenant-a", 1, 1024, 1600); err != nil {
		t.Fatalf("Transfer: %v", err)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-a"), ResourceCards); got != 2 {
		t.Fatalf("borrower quota after transfer = %d, want 2", got)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-b"), ResourceCards); got != 2 {
		t.Fatalf("lender quota after transfer = %d, want 2", got)
	}
	// Region isolation: region-b capacity cannot satisfy region-a.
	if _, err := coordinator.Reserve("region-a", "tenant-b", "res-a2", 1, 1024, 1, 1, 1700); err != nil {
		t.Fatalf("reserve region-a with tenant-b: %v", err)
	}
	if got := ledger.Balance(FreeAccount("region-a"), ResourceCards); got != 3 {
		t.Fatalf("region-a free cards = %d, want 3", got)
	}
}

func TestCoordinatorPlanAndEpochFencing(t *testing.T) {
	coordinator := newTestCoordinator(t)
	ledger := coordinator.Ledger()
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1100); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AdvanceRegionEpoch("region-a", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-2", 1, 1024, 1, 1, 1200); !errors.Is(err, ErrFenced) {
		t.Fatalf("stale epoch reserve error = %v", err)
	}
	if err := ledger.AdvancePlanVersion("region-a", 3); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-3", 1, 1024, 2, 2, 1300); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("stale plan reserve error = %v", err)
	}
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-4", 1, 1024, 2, 3, 1400); err != nil {
		t.Fatalf("current epoch and plan reserve: %v", err)
	}
	if _, err := coordinator.Settle("region-a", "res-1", "lease-1", 2, 2, 1500); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("stale plan settle error = %v", err)
	}
	if _, err := coordinator.Settle("region-a", "res-1", "lease-1", 2, 3, 1500); err != nil {
		t.Fatalf("settle at current epoch and plan: %v", err)
	}
	if _, err := coordinator.Release("region-a", "missing", 2, 3, 1600); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("unknown lease release error = %v", err)
	}
}

func TestMultiRegionConservationAndConcurrentReservation(t *testing.T) {
	coordinator := newTestCoordinator(t)
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-a1", 2, 4096, 1, 1, 1100); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Settle("region-a", "res-a1", "lease-a1", 1, 1, 1200); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Reserve("region-b", "tenant-b", "res-b1", 1, 2048, 1, 1, 1300); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Settle("region-b", "res-b1", "lease-b1", 1, 1, 1400); err != nil {
		t.Fatal(err)
	}
	// Region-b has one card left; concurrent callers racing for it must yield
	// at most one accepted reservation and no negative balance.
	var wait sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			_, err := coordinator.Reserve("region-b", "tenant-b", "race-"+string(rune('a'+index)), 1, 1024, 1, 1, 1500)
			results <- err
		}(i)
	}
	wait.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrInsufficientBalance) {
			t.Fatalf("unexpected race reserve error: %v", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("concurrent reservations accepted = %d, want 1", accepted)
	}
	if got := coordinator.Ledger().Balance(FreeAccount("region-b"), ResourceCards); got != 0 {
		t.Fatalf("region-b free cards = %d, want 0", got)
	}
	assertConservation(t, coordinator.Ledger(), map[string]map[Resource]int64{
		"region-a": {ResourceCards: 4, ResourceMemoryMiB: 8192},
		"region-b": {ResourceCards: 2, ResourceMemoryMiB: 4096},
	})
	if err := coordinator.Ledger().Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func assertConservation(t *testing.T, ledger *Ledger, capacities map[string]map[Resource]int64) {
	t.Helper()
	for region, resources := range capacities {
		for resource, capacity := range resources {
			inUseAndReserved := int64(0)
			for _, account := range ledger.Accounts() {
				if account.Resource != resource {
					continue
				}
				if len(account.Account) > len("reserved/"+region+"/") && account.Account[:len("reserved/"+region+"/")] == "reserved/"+region+"/" {
					inUseAndReserved += account.Balance
				}
				if len(account.Account) > len("inuse/"+region+"/") && account.Account[:len("inuse/"+region+"/")] == "inuse/"+region+"/" {
					inUseAndReserved += account.Balance
				}
			}
			if free := ledger.Balance(FreeAccount(region), resource); free < 0 {
				t.Fatalf("%s %s free balance is negative: %d", region, resource, free)
			}
			if supply := ledger.Balance(SupplyAccount(region), resource); supply > 0 {
				t.Fatalf("%s %s supply balance must not be positive: %d", region, resource, supply)
			}
			if total := ledger.Balance(FreeAccount(region), resource) + inUseAndReserved; total != capacity {
				t.Fatalf("%s %s regional total = %d, want %d", region, resource, total, capacity)
			}
		}
	}
}

func TestCoordinatorReconcileIncludesReservationOnlyTenants(t *testing.T) {
	coordinator := newTestCoordinator(t)
	if _, err := coordinator.Reserve("region-a", "tenant-b", "res-1", 2, 3072, 1, 1, 1100); err != nil {
		t.Fatal(err)
	}
	diffs := coordinator.Reconcile(RegionReportFor("region-a", 1))
	foundCards := false
	foundMemory := false
	for _, diff := range diffs {
		if diff.Kind != "reserved_balance_mismatch" || diff.Tenant != "tenant-b" {
			continue
		}
		switch diff.Resource {
		case string(ResourceCards):
			foundCards = diff.Ledger == 2 && diff.Reported == 0
		case string(ResourceMemoryMiB):
			foundMemory = diff.Ledger == 3072 && diff.Reported == 0
		}
	}
	if !foundCards || !foundMemory {
		t.Fatalf("reservation-only tenant differences = %+v, want cards and memory reserved gaps", diffs)
	}
}

func TestCoordinatorRejectsAmbiguousIdentifiersAndIsolatesQuotaSupply(t *testing.T) {
	coordinator := newTestCoordinator(t)
	for _, testCase := range []struct {
		name string
		run  func() error
	}{
		{"region slash", func() error { return coordinator.OpenRegion("region/a", 1, 1024, 1000) }},
		{"tenant slash", func() error { return coordinator.SetQuota("tenant/a", 1, 1024, 1000) }},
		{"reservation slash", func() error {
			_, err := coordinator.Reserve("region-a", "tenant-a", "res/1", 1, 1024, 1, 1, 1100)
			return err
		}},
		{"lease slash", func() error {
			if _, err := coordinator.Reserve("region-a", "tenant-a", "res-ok", 1, 1024, 1, 1, 1100); err != nil {
				return err
			}
			_, err := coordinator.Settle("region-a", "res-ok", "lease/1", 1, 1, 1200)
			return err
		}},
		{"move key slash", func() error {
			_, err := coordinator.Borrow("loan/1", "tenant-a", "tenant-b", 1, 1024, 1300)
			return err
		}},
	} {
		if err := testCase.run(); !errors.Is(err, ErrInvalidTransaction) {
			t.Fatalf("%s error = %v, want ErrInvalidTransaction", testCase.name, err)
		}
	}

	isolated := NewCoordinator()
	if err := isolated.OpenRegion("quota", 1, 1024, 1000); err != nil {
		t.Fatal(err)
	}
	if err := isolated.SetQuota("tenant-a", 1, 1024, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := isolated.Reserve("quota", "tenant-a", "res-1", 1, 1024, 1, 1, 1100); err != nil {
		t.Fatal(err)
	}
	ledger := isolated.Ledger()
	if SupplyAccount("quota") == QuotaSupplyAccount() {
		t.Fatal("region quota supply collides with quota supply account")
	}
	if got := ledger.Balance(SupplyAccount("quota"), ResourceCards); got != -1 {
		t.Fatalf("region quota supply cards = %d, want -1", got)
	}
	if got := ledger.Balance(QuotaSupplyAccount(), ResourceCards); got != -1 {
		t.Fatalf("quota supply cards = %d, want -1", got)
	}
	if got := ledger.Balance(ReservedAccount("quota", "tenant-a"), ResourceCards); got != 1 {
		t.Fatalf("region quota reserved cards = %d, want 1", got)
	}
	if err := ledger.Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}

	colon := NewCoordinator()
	if err := colon.OpenRegion("a:b", 1, 1024, 1000); err != nil {
		t.Fatal(err)
	}
	if err := colon.OpenRegion("a", 1, 1024, 1000); err != nil {
		t.Fatal(err)
	}
	if err := colon.SetQuota("tenant-a", 2, 2048, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := colon.Reserve("a:b", "tenant-a", "c", 1, 1024, 1, 1, 1100); err != nil {
		t.Fatalf("reserve region a:b: %v", err)
	}
	if _, err := colon.Reserve("a", "tenant-a", "b:c", 1, 1024, 1, 1, 1100); err != nil {
		t.Fatalf("reserve region a: %v", err)
	}
	if got := colon.Ledger().Balance(ReservedAccount("a:b", "tenant-a"), ResourceCards); got != 1 {
		t.Fatalf("region a:b reserved = %d, want 1", got)
	}
	if got := colon.Ledger().Balance(ReservedAccount("a", "tenant-a"), ResourceCards); got != 1 {
		t.Fatalf("region a reserved = %d, want 1", got)
	}
	if err := colon.Ledger().Verify(); err != nil {
		t.Fatalf("Verify colon names: %v", err)
	}
}

func TestCoordinatorReserveReplayAfterTerminalReservationState(t *testing.T) {
	coordinator := newTestCoordinator(t)
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1100); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Settle("region-a", "res-1", "lease-1", 1, 1, 1200); err != nil {
		t.Fatal(err)
	}
	beforeRevision := coordinator.Ledger().Revision()
	beforeAccounts := coordinator.Ledger().Accounts()
	if replayed, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 1, 1024, 1, 1, 1300); err != nil || !replayed {
		t.Fatalf("Reserve replay after settle = %v, %v; want replayed", replayed, err)
	}
	if coordinator.Ledger().Revision() != beforeRevision || !reflect.DeepEqual(coordinator.Ledger().Accounts(), beforeAccounts) {
		t.Fatalf("Reserve replay after settle mutated ledger")
	}
	if reservation := coordinator.reservationLocked("region-a", "res-1"); reservation == nil || reservation.Status != "settled" {
		t.Fatalf("reservation after settle replay = %+v", reservation)
	}
	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-1", 2, 1024, 1, 1, 1300); !errors.Is(err, ErrInvalidReservationState) {
		t.Fatalf("Reserve different payload after settle error = %v", err)
	}

	if _, err := coordinator.Reserve("region-a", "tenant-a", "res-2", 1, 1024, 1, 1, 1400); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Compensate("region-a", "res-2", 1, 1, 1500); err != nil {
		t.Fatal(err)
	}
	beforeRevision = coordinator.Ledger().Revision()
	beforeAccounts = coordinator.Ledger().Accounts()
	if replayed, err := coordinator.Reserve("region-a", "tenant-a", "res-2", 1, 1024, 1, 1, 1600); err != nil || !replayed {
		t.Fatalf("Reserve replay after compensate = %v, %v; want replayed", replayed, err)
	}
	if coordinator.Ledger().Revision() != beforeRevision || !reflect.DeepEqual(coordinator.Ledger().Accounts(), beforeAccounts) {
		t.Fatalf("Reserve replay after compensate mutated ledger")
	}
	if reservation := coordinator.reservationLocked("region-a", "res-2"); reservation == nil || reservation.Status != "compensated" {
		t.Fatalf("reservation after compensate replay = %+v", reservation)
	}
	if _, err := coordinator.Settle("region-a", "res-2", "lease-2", 1, 1, 1600); !errors.Is(err, ErrInvalidReservationState) {
		t.Fatalf("Settle compensated reservation error = %v", err)
	}
}

func hasDifference(diffs []Difference, kind, leaseID string) bool {
	for _, diff := range diffs {
		if diff.Kind == kind && (leaseID == "" || diff.LeaseID == leaseID) {
			return true
		}
	}
	return false
}

func sortedDifferences(diffs []Difference) bool {
	for i := 1; i < len(diffs); i++ {
		left, right := diffs[i-1], diffs[i]
		if left.Kind > right.Kind ||
			(left.Kind == right.Kind && left.LeaseID > right.LeaseID) ||
			(left.Kind == right.Kind && left.LeaseID == right.LeaseID && left.Tenant > right.Tenant) ||
			(left.Kind == right.Kind && left.LeaseID == right.LeaseID && left.Tenant == right.Tenant && left.Resource > right.Resource) {
			return false
		}
	}
	return true
}
