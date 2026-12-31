package capacityledger

import (
	"fmt"
	"sort"
	"sync"
)

// Reservation is a global quota/capacity reservation for a future local lease.
// It is not a lease: the local region remains the authority that creates and
// terminates leases.
type Reservation struct {
	ID        string
	Region    string
	Tenant    string
	Cards     int64
	MemoryMiB int64
	Status    string
	LeaseID   string
}

// LeaseRecord mirrors a settled local lease for reconciliation. The ledger
// records its capacity/quota position; the local region owns its actual state.
type LeaseRecord struct {
	ID            string
	Region        string
	Tenant        string
	ReservationID string
	Cards         int64
	MemoryMiB     int64
	Status        string
}

// Coordinator composes regional capacity reservations, quota tokens, local
// lease settlement, and reconciliation over one ledger. It is a deterministic
// model of the global/regional boundary: it never creates a local lease and
// treats region epochs and plan versions as fencing inputs.
type Coordinator struct {
	mu           sync.Mutex
	ledger       *Ledger
	reservations map[string]map[string]*Reservation
	leases       map[string]map[string]*LeaseRecord
}

// NewCoordinator creates an empty coordinator with its own ledger.
func NewCoordinator() *Coordinator {
	return &Coordinator{
		ledger:       New(),
		reservations: make(map[string]map[string]*Reservation),
		leases:       make(map[string]map[string]*LeaseRecord),
	}
}

// Ledger returns the underlying append-only ledger.
func (c *Coordinator) Ledger() *Ledger { return c.ledger }

// OpenRegion posts the opening capacity for a region and establishes epoch 1.
// Repeating the same opening is idempotent; changing the capacity conflicts.
func (c *Coordinator) OpenRegion(region string, cards, memoryMiB, atMillis int64) error {
	if err := validateRegion(region); err != nil {
		return err
	}
	if cards < 0 || memoryMiB < 0 || (cards == 0 && memoryMiB == 0) || atMillis < 0 {
		return fmt.Errorf("%w: region capacity must be positive and at_millis non-negative", ErrInvalidTransaction)
	}
	entries := make([]Entry, 0, 4)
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
	c.mu.Lock()
	defer c.mu.Unlock()
	tx := Transaction{
		ID: "open-region:" + escapeKeyPart(region), IdempotencyKey: "open-region:" + escapeKeyPart(region),
		Kind: KindOpening, AtMillis: atMillis, Entries: entries,
	}
	if _, _, err := c.ledger.Append(tx); err != nil {
		return err
	}
	epoch, ok := c.ledger.RegionEpoch(region)
	if !ok || epoch == 0 {
		return c.ledger.AdvanceRegionEpoch(region, 1)
	}
	return nil
}

// SetQuota posts the opening tenant quota tokens. Repeating the same quota is
// idempotent; changing it conflicts and requires a new ledger.
func (c *Coordinator) SetQuota(tenant string, cards, memoryMiB, atMillis int64) error {
	if err := validateTenant(tenant); err != nil {
		return err
	}
	if cards < 0 || memoryMiB < 0 || (cards == 0 && memoryMiB == 0) || atMillis < 0 {
		return fmt.Errorf("%w: quota must be positive and at_millis non-negative", ErrInvalidTransaction)
	}
	entries := make([]Entry, 0, 4)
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
	tx := Transaction{
		ID: "open-quota:" + escapeKeyPart(tenant), IdempotencyKey: "open-quota:" + escapeKeyPart(tenant),
		Kind: KindOpening, AtMillis: atMillis, Entries: entries,
	}
	_, _, err := c.ledger.Append(tx)
	return err
}

// Reserve moves regional free capacity into a tenant reservation and moves
// tenant quota tokens from available to reserved. It fails closed when capacity
// or quota is insufficient, the region epoch is stale, or the plan version is
// stale.
func (c *Coordinator) Reserve(region, tenant, reservationID string, cards, memoryMiB int64, epoch, planVersion uint64, atMillis int64) (bool, error) {
	if err := validateRegion(region); err != nil {
		return false, err
	}
	if err := validateTenant(tenant); err != nil {
		return false, err
	}
	if err := validSegment("reservation id", reservationID); err != nil {
		return false, err
	}
	if cards < 0 || memoryMiB < 0 || (cards == 0 && memoryMiB == 0) || atMillis < 0 {
		return false, fmt.Errorf("%w: reservation resources must be non-negative and non-zero", ErrInvalidTransaction)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing := c.reservationLocked(region, reservationID); existing != nil {
		if existing.Tenant != tenant || existing.Cards != cards || existing.MemoryMiB != memoryMiB {
			return false, fmt.Errorf("%w: reservation %q payload differs", ErrInvalidReservationState, reservationID)
		}
		// An identical retry after settlement or compensation still replays
		// the stored reserve transaction without changing reservation state.
	}
	entries := reservationEntries(region, tenant, cards, memoryMiB, false)
	tx := Transaction{
		ID:             "reserve:" + escapeKeyPart(region) + ":" + escapeKeyPart(reservationID),
		IdempotencyKey: "reserve:" + escapeKeyPart(region) + ":" + escapeKeyPart(reservationID),
		Kind:           KindReserve, Region: region, Epoch: epoch, PlanVersion: planVersion,
		ReferenceID: reservationID, AtMillis: atMillis, Entries: entries,
	}
	_, replayed, err := c.ledger.Append(tx)
	if err != nil {
		return false, err
	}
	if c.reservationLocked(region, reservationID) == nil {
		c.setReservationLocked(&Reservation{
			ID: reservationID, Region: region, Tenant: tenant, Cards: cards, MemoryMiB: memoryMiB, Status: "reserved",
		})
	}
	return replayed, nil
}

// Settle moves a reservation into active in-use positions after the local
// region reports an active lease bound to that reservation.
func (c *Coordinator) Settle(region, reservationID, leaseID string, epoch, planVersion uint64, atMillis int64) (bool, error) {
	if err := validateRegion(region); err != nil {
		return false, err
	}
	if err := validSegment("reservation id", reservationID); err != nil {
		return false, err
	}
	if err := validSegment("lease id", leaseID); err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	reservation := c.reservationLocked(region, reservationID)
	if reservation == nil {
		return false, fmt.Errorf("%w: %s/%s", ErrUnknownReservation, region, reservationID)
	}
	if reservation.Status == "settled" && reservation.LeaseID == leaseID {
		return true, nil
	}
	if reservation.Status != "reserved" {
		return false, fmt.Errorf("%w: reservation %s/%s is %q", ErrInvalidReservationState, region, reservationID, reservation.Status)
	}
	if existing := c.leaseLocked(region, leaseID); existing != nil && existing.ReservationID != reservationID {
		return false, fmt.Errorf("%w: lease %s/%s already settles reservation %q", ErrInvalidReservationState, region, leaseID, existing.ReservationID)
	}
	entries := settlementEntries(region, reservation.Tenant, reservation.Cards, reservation.MemoryMiB)
	tx := Transaction{
		ID:             "settle:" + escapeKeyPart(region) + ":" + escapeKeyPart(leaseID),
		IdempotencyKey: "settle:" + escapeKeyPart(region) + ":" + escapeKeyPart(leaseID),
		Kind:           KindSettle, Region: region, Epoch: epoch, PlanVersion: planVersion,
		ReferenceID: leaseID, AtMillis: atMillis, Entries: entries,
	}
	_, replayed, err := c.ledger.Append(tx)
	if err != nil {
		return false, err
	}
	reservation.Status = "settled"
	reservation.LeaseID = leaseID
	c.setLeaseLocked(&LeaseRecord{
		ID: leaseID, Region: region, Tenant: reservation.Tenant, ReservationID: reservation.ID,
		Cards: reservation.Cards, MemoryMiB: reservation.MemoryMiB, Status: "active",
	})
	return replayed, nil
}

// Compensate cancels an unsettled reservation and returns capacity and quota
// exactly once.
func (c *Coordinator) Compensate(region, reservationID string, epoch, planVersion uint64, atMillis int64) (bool, error) {
	if err := validateRegion(region); err != nil {
		return false, err
	}
	if err := validSegment("reservation id", reservationID); err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	reservation := c.reservationLocked(region, reservationID)
	if reservation == nil {
		return false, fmt.Errorf("%w: %s/%s", ErrUnknownReservation, region, reservationID)
	}
	if reservation.Status == "compensated" {
		return true, nil
	}
	if reservation.Status != "reserved" {
		return false, fmt.Errorf("%w: reservation %s/%s is %q", ErrInvalidReservationState, region, reservationID, reservation.Status)
	}
	entries := reservationEntries(region, reservation.Tenant, reservation.Cards, reservation.MemoryMiB, true)
	tx := Transaction{
		ID:             "compensate:" + escapeKeyPart(region) + ":" + escapeKeyPart(reservationID),
		IdempotencyKey: "compensate:" + escapeKeyPart(region) + ":" + escapeKeyPart(reservationID),
		Kind:           KindCompensate, Region: region, Epoch: epoch, PlanVersion: planVersion,
		ReferenceID: reservationID, AtMillis: atMillis, Entries: entries,
	}
	_, replayed, err := c.ledger.Append(tx)
	if err != nil {
		return false, err
	}
	reservation.Status = "compensated"
	return replayed, nil
}

// Release returns regional capacity and tenant quota from an active settled
// lease after the local region supplies terminal evidence.
func (c *Coordinator) Release(region, leaseID string, epoch, planVersion uint64, atMillis int64) (bool, error) {
	if err := validateRegion(region); err != nil {
		return false, err
	}
	if err := validSegment("lease id", leaseID); err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	record := c.leaseLocked(region, leaseID)
	if record == nil {
		return false, fmt.Errorf("%w: %s/%s", ErrUnknownLease, region, leaseID)
	}
	if record.Status == "released" {
		return true, nil
	}
	if record.Status != "active" {
		return false, fmt.Errorf("%w: lease %s/%s is %q", ErrInvalidReservationState, region, leaseID, record.Status)
	}
	entries := releaseEntries(region, record.Tenant, record.Cards, record.MemoryMiB)
	tx := Transaction{
		ID:             "release:" + escapeKeyPart(region) + ":" + escapeKeyPart(leaseID),
		IdempotencyKey: "release:" + escapeKeyPart(region) + ":" + escapeKeyPart(leaseID),
		Kind:           KindRelease, Region: region, Epoch: epoch, PlanVersion: planVersion,
		ReferenceID: leaseID, AtMillis: atMillis, Entries: entries,
	}
	_, replayed, err := c.ledger.Append(tx)
	if err != nil {
		return false, err
	}
	record.Status = "released"
	if reservation := c.reservationLocked(region, record.ReservationID); reservation != nil {
		reservation.Status = "released"
	}
	return replayed, nil
}

// Borrow moves tenant quota tokens from one tenant to another. The move is
// global (no region scope); it creates no local lease and no physical capacity.
func (c *Coordinator) Borrow(key, fromTenant, toTenant string, cards, memoryMiB, atMillis int64) (bool, error) {
	return c.postQuotaMove(KindBorrow, key, fromTenant, toTenant, cards, memoryMiB, atMillis)
}

// Repay reverses a quota borrow between tenants.
func (c *Coordinator) Repay(key, fromTenant, toTenant string, cards, memoryMiB, atMillis int64) (bool, error) {
	return c.postQuotaMove(KindRepay, key, fromTenant, toTenant, cards, memoryMiB, atMillis)
}

// Transfer permanently moves tenant quota tokens between tenants.
func (c *Coordinator) Transfer(key, fromTenant, toTenant string, cards, memoryMiB, atMillis int64) (bool, error) {
	return c.postQuotaMove(KindTransfer, key, fromTenant, toTenant, cards, memoryMiB, atMillis)
}

func (c *Coordinator) postQuotaMove(kind Kind, key, fromTenant, toTenant string, cards, memoryMiB, atMillis int64) (bool, error) {
	if err := validSegment("move key", key); err != nil {
		return false, err
	}
	if err := validateTenant(fromTenant); err != nil {
		return false, err
	}
	if err := validateTenant(toTenant); err != nil {
		return false, err
	}
	if fromTenant == toTenant {
		return false, fmt.Errorf("%w: quota move requires distinct tenants", ErrInvalidTransaction)
	}
	if cards < 0 || memoryMiB < 0 || (cards == 0 && memoryMiB == 0) || atMillis < 0 {
		return false, fmt.Errorf("%w: quota move resources must be non-negative and non-zero", ErrInvalidTransaction)
	}
	entries := make([]Entry, 0, 4)
	if cards > 0 {
		entries = append(entries,
			Entry{Account: QuotaAvailableAccount(fromTenant), Resource: ResourceCards, Delta: -cards},
			Entry{Account: QuotaAvailableAccount(toTenant), Resource: ResourceCards, Delta: cards},
		)
	}
	if memoryMiB > 0 {
		entries = append(entries,
			Entry{Account: QuotaAvailableAccount(fromTenant), Resource: ResourceMemoryMiB, Delta: -memoryMiB},
			Entry{Account: QuotaAvailableAccount(toTenant), Resource: ResourceMemoryMiB, Delta: memoryMiB},
		)
	}
	tx := Transaction{
		ID: string(kind) + ":" + escapeKeyPart(key), IdempotencyKey: string(kind) + ":" + escapeKeyPart(key),
		Kind: kind, ReferenceID: key, AtMillis: atMillis, Entries: entries,
	}
	_, replayed, err := c.ledger.Append(tx)
	return replayed, err
}

// LeaseObservation is one local lease reported by a region for reconciliation.
// State is "pending" for an admitted reservation not yet active or "active" for
// a lease settled into the ledger.
type LeaseObservation struct {
	ID        string
	Tenant    string
	Cards     int64
	MemoryMiB int64
	State     string
}

// RegionReport is a local authority's observation for one region epoch.
type RegionReport struct {
	Region string
	Epoch  uint64
	Leases []LeaseObservation
}

// Difference describes one ledger/local reconciliation gap. It is a report,
// not an automatic mutation: operators or a later reconciler decide whether a
// local authority or the ledger is authoritative for the disputed record.
type Difference struct {
	Kind     string
	Region   string
	LeaseID  string
	Tenant   string
	Resource string
	Ledger   int64
	Reported int64
}

// Reconcile compares a region report at its current epoch against ledger
// positions and settled lease records. A mismatched epoch returns only a
// fail-closed epoch difference. The result is sorted deterministically.
func (c *Coordinator) Reconcile(report RegionReport) []Difference {
	if err := validateRegion(report.Region); err != nil {
		return []Difference{{Kind: "invalid_region", Region: report.Region}}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	epoch, ok := c.ledger.RegionEpoch(report.Region)
	if !ok {
		return []Difference{{Kind: "unknown_region", Region: report.Region}}
	}
	if report.Epoch != epoch {
		return []Difference{{
			Kind: "stale_epoch", Region: report.Region,
			Ledger: int64(epoch), Reported: int64(report.Epoch),
		}}
	}
	differences := make([]Difference, 0)
	expectedActive := make(map[string]LeaseRecord)
	for id, record := range c.leases[report.Region] {
		if record.Status == "active" {
			expectedActive[id] = *record
		}
	}
	reportedActive := make(map[string]LeaseObservation)
	reportedPending := make(map[string]LeaseObservation)
	for _, lease := range report.Leases {
		if err := validSegment("lease id", lease.ID); err != nil {
			differences = append(differences, Difference{Kind: "invalid_lease_id", Region: report.Region, Tenant: lease.Tenant})
			continue
		}
		if err := validateTenant(lease.Tenant); err != nil {
			differences = append(differences, Difference{Kind: "invalid_tenant", Region: report.Region, LeaseID: lease.ID})
			continue
		}
		if lease.Cards < 0 || lease.MemoryMiB < 0 {
			differences = append(differences, Difference{Kind: "invalid_resources", Region: report.Region, LeaseID: lease.ID, Tenant: lease.Tenant})
			continue
		}
		switch lease.State {
		case "active":
			if _, duplicate := reportedActive[lease.ID]; duplicate {
				differences = append(differences, Difference{Kind: "duplicate_lease", Region: report.Region, LeaseID: lease.ID, Tenant: lease.Tenant})
				continue
			}
			reportedActive[lease.ID] = lease
		case "pending":
			if _, duplicate := reportedPending[lease.ID]; duplicate {
				differences = append(differences, Difference{Kind: "duplicate_lease", Region: report.Region, LeaseID: lease.ID, Tenant: lease.Tenant})
				continue
			}
			reportedPending[lease.ID] = lease
		default:
			differences = append(differences, Difference{Kind: "invalid_lease_state", Region: report.Region, LeaseID: lease.ID, Tenant: lease.Tenant})
		}
	}
	for id, reported := range reportedActive {
		expected, ok := expectedActive[id]
		if !ok {
			differences = append(differences, Difference{Kind: "unexpected_local_lease", Region: report.Region, LeaseID: id, Tenant: reported.Tenant, Reported: reported.Cards})
			continue
		}
		if reported.Tenant != expected.Tenant {
			differences = append(differences, Difference{Kind: "lease_tenant_mismatch", Region: report.Region, LeaseID: id, Tenant: expected.Tenant, Reported: 0, Ledger: 1})
		}
		if reported.Cards != expected.Cards {
			differences = append(differences, Difference{Kind: "lease_cards_mismatch", Region: report.Region, LeaseID: id, Tenant: reported.Tenant, Resource: string(ResourceCards), Ledger: expected.Cards, Reported: reported.Cards})
		}
		if reported.MemoryMiB != expected.MemoryMiB {
			differences = append(differences, Difference{Kind: "lease_memory_mismatch", Region: report.Region, LeaseID: id, Tenant: reported.Tenant, Resource: string(ResourceMemoryMiB), Ledger: expected.MemoryMiB, Reported: reported.MemoryMiB})
		}
	}
	for id, expected := range expectedActive {
		if _, ok := reportedActive[id]; !ok {
			differences = append(differences, Difference{Kind: "missing_local_lease", Region: report.Region, LeaseID: id, Tenant: expected.Tenant, Ledger: expected.Cards})
		}
	}
	for _, tenant := range tenantsIn(reportedActive, reportedPending, c.leases[report.Region], c.reservations[report.Region]) {
		for _, resource := range []Resource{ResourceCards, ResourceMemoryMiB} {
			ledgerInUse := c.ledger.Balance(InUseAccount(report.Region, tenant), resource)
			reportedInUse := sumReported(reportedActive, tenant, resource)
			if ledgerInUse != reportedInUse {
				differences = append(differences, Difference{Kind: "inuse_balance_mismatch", Region: report.Region, Tenant: tenant, Resource: string(resource), Ledger: ledgerInUse, Reported: reportedInUse})
			}
			ledgerReserved := c.ledger.Balance(ReservedAccount(report.Region, tenant), resource)
			reportedReserved := sumReported(reportedPending, tenant, resource)
			if ledgerReserved != reportedReserved {
				differences = append(differences, Difference{Kind: "reserved_balance_mismatch", Region: report.Region, Tenant: tenant, Resource: string(resource), Ledger: ledgerReserved, Reported: reportedReserved})
			}
		}
	}
	sort.Slice(differences, func(i, j int) bool {
		left, right := differences[i], differences[j]
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.LeaseID != right.LeaseID {
			return left.LeaseID < right.LeaseID
		}
		if left.Tenant != right.Tenant {
			return left.Tenant < right.Tenant
		}
		return left.Resource < right.Resource
	})
	return differences
}

func reservationEntries(region, tenant string, cards, memoryMiB int64, invert bool) []Entry {
	sign := int64(1)
	if invert {
		sign = -1
	}
	entries := make([]Entry, 0, 8)
	if cards > 0 {
		entries = append(entries,
			Entry{Account: FreeAccount(region), Resource: ResourceCards, Delta: -cards * sign},
			Entry{Account: ReservedAccount(region, tenant), Resource: ResourceCards, Delta: cards * sign},
			Entry{Account: QuotaAvailableAccount(tenant), Resource: ResourceCards, Delta: -cards * sign},
			Entry{Account: QuotaReservedAccount(tenant), Resource: ResourceCards, Delta: cards * sign},
		)
	}
	if memoryMiB > 0 {
		entries = append(entries,
			Entry{Account: FreeAccount(region), Resource: ResourceMemoryMiB, Delta: -memoryMiB * sign},
			Entry{Account: ReservedAccount(region, tenant), Resource: ResourceMemoryMiB, Delta: memoryMiB * sign},
			Entry{Account: QuotaAvailableAccount(tenant), Resource: ResourceMemoryMiB, Delta: -memoryMiB * sign},
			Entry{Account: QuotaReservedAccount(tenant), Resource: ResourceMemoryMiB, Delta: memoryMiB * sign},
		)
	}
	return entries
}

func settlementEntries(region, tenant string, cards, memoryMiB int64) []Entry {
	entries := make([]Entry, 0, 8)
	if cards > 0 {
		entries = append(entries,
			Entry{Account: ReservedAccount(region, tenant), Resource: ResourceCards, Delta: -cards},
			Entry{Account: InUseAccount(region, tenant), Resource: ResourceCards, Delta: cards},
			Entry{Account: QuotaReservedAccount(tenant), Resource: ResourceCards, Delta: -cards},
			Entry{Account: QuotaInUseAccount(tenant), Resource: ResourceCards, Delta: cards},
		)
	}
	if memoryMiB > 0 {
		entries = append(entries,
			Entry{Account: ReservedAccount(region, tenant), Resource: ResourceMemoryMiB, Delta: -memoryMiB},
			Entry{Account: InUseAccount(region, tenant), Resource: ResourceMemoryMiB, Delta: memoryMiB},
			Entry{Account: QuotaReservedAccount(tenant), Resource: ResourceMemoryMiB, Delta: -memoryMiB},
			Entry{Account: QuotaInUseAccount(tenant), Resource: ResourceMemoryMiB, Delta: memoryMiB},
		)
	}
	return entries
}

func releaseEntries(region, tenant string, cards, memoryMiB int64) []Entry {
	entries := make([]Entry, 0, 8)
	if cards > 0 {
		entries = append(entries,
			Entry{Account: InUseAccount(region, tenant), Resource: ResourceCards, Delta: -cards},
			Entry{Account: FreeAccount(region), Resource: ResourceCards, Delta: cards},
			Entry{Account: QuotaInUseAccount(tenant), Resource: ResourceCards, Delta: -cards},
			Entry{Account: QuotaAvailableAccount(tenant), Resource: ResourceCards, Delta: cards},
		)
	}
	if memoryMiB > 0 {
		entries = append(entries,
			Entry{Account: InUseAccount(region, tenant), Resource: ResourceMemoryMiB, Delta: -memoryMiB},
			Entry{Account: FreeAccount(region), Resource: ResourceMemoryMiB, Delta: memoryMiB},
			Entry{Account: QuotaInUseAccount(tenant), Resource: ResourceMemoryMiB, Delta: -memoryMiB},
			Entry{Account: QuotaAvailableAccount(tenant), Resource: ResourceMemoryMiB, Delta: memoryMiB},
		)
	}
	return entries
}

func (c *Coordinator) reservationLocked(region, id string) *Reservation {
	if regionMap := c.reservations[region]; regionMap != nil {
		return regionMap[id]
	}
	return nil
}

func (c *Coordinator) setReservationLocked(reservation *Reservation) {
	if c.reservations[reservation.Region] == nil {
		c.reservations[reservation.Region] = make(map[string]*Reservation)
	}
	c.reservations[reservation.Region][reservation.ID] = reservation
}

func (c *Coordinator) leaseLocked(region, id string) *LeaseRecord {
	if regionMap := c.leases[region]; regionMap != nil {
		return regionMap[id]
	}
	return nil
}

func (c *Coordinator) setLeaseLocked(record *LeaseRecord) {
	if c.leases[record.Region] == nil {
		c.leases[record.Region] = make(map[string]*LeaseRecord)
	}
	c.leases[record.Region][record.ID] = record
}

func tenantsIn(active, pending map[string]LeaseObservation, settled map[string]*LeaseRecord, reservations map[string]*Reservation) []string {
	set := make(map[string]struct{})
	for _, lease := range active {
		set[lease.Tenant] = struct{}{}
	}
	for _, lease := range pending {
		set[lease.Tenant] = struct{}{}
	}
	for _, record := range settled {
		set[record.Tenant] = struct{}{}
	}
	for _, reservation := range reservations {
		set[reservation.Tenant] = struct{}{}
	}
	tenants := make([]string, 0, len(set))
	for tenant := range set {
		tenants = append(tenants, tenant)
	}
	sort.Strings(tenants)
	return tenants
}

func sumReported(leases map[string]LeaseObservation, tenant string, resource Resource) int64 {
	var total int64
	for _, lease := range leases {
		if lease.Tenant != tenant {
			continue
		}
		if resource == ResourceCards {
			total += lease.Cards
		} else {
			total += lease.MemoryMiB
		}
	}
	return total
}

// RegionReportFor is a small helper for tests and models that builds a report
// from active lease observations.
func RegionReportFor(region string, epoch uint64, leases ...LeaseObservation) RegionReport {
	return RegionReport{Region: region, Epoch: epoch, Leases: append([]LeaseObservation(nil), leases...)}
}
