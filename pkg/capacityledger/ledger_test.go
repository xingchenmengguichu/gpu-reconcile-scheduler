package capacityledger

import (
	"errors"
	"testing"
)

func openingRegion(t *testing.T, ledger *Ledger, region string, cards, memoryMiB, atMillis int64) {
	t.Helper()
	entries := []Entry{}
	if cards > 0 {
		entries = append(entries,
			Entry{Account: SupplyAccount(region), Resource: ResourceCards, Delta: -cards},
			Entry{Account: FreeAccount(region), Resource: ResourceCards, Delta: cards},
		)
	}
	if memoryMiB > 0 {
		entries = append(entries,
			Entry{Account: SupplyAccount(region), Resource: ResourceMemoryMiB, Delta: -memoryMiB},
			Entry{Account: FreeAccount(region), Resource: ResourceMemoryMiB, Delta: memoryMiB},
		)
	}
	if _, _, err := ledger.Append(Transaction{
		ID: "opening:" + region, IdempotencyKey: "opening:" + region,
		Kind: KindOpening, AtMillis: atMillis, Entries: entries,
	}); err != nil {
		t.Fatalf("opening region %s: %v", region, err)
	}
	if err := ledger.AdvanceRegionEpoch(region, 1); err != nil {
		t.Fatalf("advance region epoch: %v", err)
	}
}

func openingQuota(t *testing.T, ledger *Ledger, tenant string, cards, memoryMiB, atMillis int64) {
	t.Helper()
	entries := []Entry{}
	if cards > 0 {
		entries = append(entries,
			Entry{Account: QuotaSupplyAccount(), Resource: ResourceCards, Delta: -cards},
			Entry{Account: QuotaAvailableAccount(tenant), Resource: ResourceCards, Delta: cards},
		)
	}
	if memoryMiB > 0 {
		entries = append(entries,
			Entry{Account: QuotaSupplyAccount(), Resource: ResourceMemoryMiB, Delta: -memoryMiB},
			Entry{Account: QuotaAvailableAccount(tenant), Resource: ResourceMemoryMiB, Delta: memoryMiB},
		)
	}
	if _, _, err := ledger.Append(Transaction{
		ID: "quota:" + tenant, IdempotencyKey: "quota:" + tenant,
		Kind: KindOpening, AtMillis: atMillis, Entries: entries,
	}); err != nil {
		t.Fatalf("opening quota %s: %v", tenant, err)
	}
}

func reserveTx(region, tenant, reservationID string, cards, memoryMiB int64, epoch, plan uint64, atMillis int64) Transaction {
	return Transaction{
		ID: "reserve:" + region + ":" + reservationID, IdempotencyKey: "reserve:" + region + ":" + reservationID,
		Kind: KindReserve, Region: region, Epoch: epoch, PlanVersion: plan, ReferenceID: reservationID,
		AtMillis: atMillis, Entries: reservationEntries(region, tenant, cards, memoryMiB, false),
	}
}

func TestLedgerDoubleEntryConservationAndIdempotency(t *testing.T) {
	ledger := New()
	openingRegion(t, ledger, "region-a", 4, 8192, 1000)
	openingQuota(t, ledger, "tenant-a", 4, 8192, 1000)
	if err := ledger.Verify(); err != nil {
		t.Fatalf("Verify after opening: %v", err)
	}
	freeBefore := ledger.Balance(FreeAccount("region-a"), ResourceCards)
	quotaBefore := ledger.Balance(QuotaAvailableAccount("tenant-a"), ResourceCards)

	tx := reserveTx("region-a", "tenant-a", "res-1", 2, 3072, 1, 1, 1100)
	stored, replayed, err := ledger.Append(tx)
	if err != nil || replayed {
		t.Fatalf("reserve Append replayed=%v err=%v", replayed, err)
	}
	if stored.IdempotencyKey != "reserve:region-a:res-1" || len(stored.Entries) != 8 {
		t.Fatalf("stored transaction = %+v", stored)
	}
	if got := ledger.Balance(FreeAccount("region-a"), ResourceCards); got != freeBefore-2 {
		t.Fatalf("free cards = %d, want %d", got, freeBefore-2)
	}
	if got := ledger.Balance(QuotaAvailableAccount("tenant-a"), ResourceCards); got != quotaBefore-2 {
		t.Fatalf("quota cards = %d, want %d", got, quotaBefore-2)
	}
	if got := ledger.Balance(ReservedAccount("region-a", "tenant-a"), ResourceMemoryMiB); got != 3072 {
		t.Fatalf("reserved memory = %d, want 3072", got)
	}
	if got := ledger.Balance(QuotaReservedAccount("tenant-a"), ResourceMemoryMiB); got != 3072 {
		t.Fatalf("quota reserved memory = %d, want 3072", got)
	}

	// A retry with the same key returns the stored transaction even after the
	// region epoch and plan version advance.
	if err := ledger.AdvanceRegionEpoch("region-a", 2); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AdvancePlanVersion("region-a", 5); err != nil {
		t.Fatal(err)
	}
	replayedStored, replayed, err := ledger.Append(tx)
	if err != nil || !replayed || !sameTransaction(replayedStored, stored) {
		t.Fatalf("idempotent replay = %+v replayed=%v err=%v", replayedStored, replayed, err)
	}
	// The same key with a different payload fails closed.
	conflict := tx
	conflict.ReferenceID = "res-other"
	if _, _, err := ledger.Append(conflict); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("idempotency conflict error = %v", err)
	}
	if err := ledger.Verify(); err != nil {
		t.Fatalf("Verify after replay: %v", err)
	}
}

func TestLedgerRejectsUnbalancedAndNegativeMutations(t *testing.T) {
	ledger := New()
	openingRegion(t, ledger, "region-a", 2, 4096, 1000)
	openingQuota(t, ledger, "tenant-a", 2, 4096, 1000)
	revision := ledger.Revision()

	unbalanced := Transaction{
		ID: "bad-unbalanced", IdempotencyKey: "bad-unbalanced", Kind: KindReserve,
		Region: "region-a", Epoch: 1, PlanVersion: 1, AtMillis: 1100,
		Entries: []Entry{{Account: FreeAccount("region-a"), Resource: ResourceCards, Delta: -1}},
	}
	if _, _, err := ledger.Append(unbalanced); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("unbalanced error = %v", err)
	}
	insufficient := reserveTx("region-a", "tenant-a", "over", 3, 1024, 1, 1, 1100)
	if _, _, err := ledger.Append(insufficient); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("insufficient error = %v", err)
	}
	immutableSupply := Transaction{
		ID: "supply-move", IdempotencyKey: "supply-move", Kind: KindBorrow,
		AtMillis: 1100,
		Entries: []Entry{
			{Account: SupplyAccount("region-a"), Resource: ResourceCards, Delta: 1},
			{Account: QuotaAvailableAccount("tenant-a"), Resource: ResourceCards, Delta: -1},
		},
	}
	if _, _, err := ledger.Append(immutableSupply); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("immutable supply error = %v", err)
	}
	if ledger.Revision() != revision {
		t.Fatalf("rejected transactions changed revision: %d -> %d", revision, ledger.Revision())
	}
	if got := ledger.Balance(FreeAccount("region-a"), ResourceCards); got != 2 {
		t.Fatalf("free cards after rejection = %d, want 2", got)
	}
}

func TestLedgerEpochAndPlanFencing(t *testing.T) {
	ledger := New()
	openingRegion(t, ledger, "region-a", 2, 4096, 1000)
	openingQuota(t, ledger, "tenant-a", 2, 4096, 1000)
	if _, _, err := ledger.Append(reserveTx("region-a", "tenant-a", "res-1", 1, 1024, 1, 2, 1100)); err != nil {
		t.Fatal(err)
	}
	staleEpoch := reserveTx("region-a", "tenant-a", "res-2", 1, 1024, 0, 2, 1100)
	if _, _, err := ledger.Append(staleEpoch); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("zero epoch error = %v", err)
	}
	if _, _, err := ledger.Append(reserveTx("region-a", "tenant-a", "res-2", 1, 1024, 2, 2, 1100)); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("future epoch error = %v", err)
	}
	if err := ledger.AdvanceRegionEpoch("region-a", 2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ledger.Append(reserveTx("region-a", "tenant-a", "res-2", 1, 1024, 1, 2, 1100)); !errors.Is(err, ErrFenced) {
		t.Fatalf("stale epoch error = %v", err)
	}
	if err := ledger.AdvanceRegionEpoch("region-a", 2); !errors.Is(err, ErrFenced) {
		t.Fatalf("equal epoch advance error = %v", err)
	}
	if err := ledger.AdvanceRegionEpoch("region-a", 3); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ledger.Append(reserveTx("region-a", "tenant-a", "res-3", 1, 1024, 3, 1, 1100)); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("stale plan error = %v", err)
	}
	if _, _, err := ledger.Append(reserveTx("region-a", "tenant-a", "res-4", 1, 1024, 3, 2, 1100)); err != nil {
		t.Fatalf("current epoch/plan reserve: %v", err)
	}
	if err := ledger.AdvancePlanVersion("region-a", 2); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("stale plan advance error = %v", err)
	}
	if err := ledger.AdvancePlanVersion("region-a", 3); err != nil {
		t.Fatal(err)
	}
	unknown := reserveTx("region-b", "tenant-a", "res-x", 1, 1024, 1, 1, 1100)
	if _, _, err := ledger.Append(unknown); !errors.Is(err, ErrUnknownRegion) {
		t.Fatalf("unknown region error = %v", err)
	}
}

func TestLedgerSnapshotsAreCopies(t *testing.T) {
	ledger := New()
	openingRegion(t, ledger, "region-a", 2, 4096, 1000)
	txs := ledger.Transactions()
	if len(txs) != 1 {
		t.Fatalf("transactions = %d, want 1", len(txs))
	}
	txs[0].Entries[0].Delta = 999
	if got := ledger.Transactions()[0].Entries[0].Delta; got == 999 {
		t.Fatal("Transactions exposed internal entry storage")
	}
	accounts := ledger.Accounts()
	if len(accounts) == 0 {
		t.Fatal("Accounts returned no balances")
	}
	for i := 1; i < len(accounts); i++ {
		if accounts[i-1].Account > accounts[i].Account ||
			(accounts[i-1].Account == accounts[i].Account && accounts[i-1].Resource > accounts[i].Resource) {
			t.Fatalf("Accounts not sorted: %+v", accounts)
		}
	}
}
