// Package regionalplan models a global planner coordinating with region-local
// lease authorities. It composes the deterministic capacity ledger without
// moving lease ownership away from the local region.
//
// A plan carries a region epoch and monotonic plan version. The local
// authority applies a plan only at its current epoch and a newer plan version,
// keeps leases idempotent by plan identity, and requires terminal evidence
// before returning capacity. A controller reserves ledger capacity, delivers
// plans, settles ledger positions, and reconciles local reports; it never
// creates or terminates a local lease directly.
package regionalplan

import (
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
)

// Plan is one immutable allocation plan for a single reservation in a region.
type Plan struct {
	ID            string
	Region        string
	ReservationID string
	Tenant        string
	Cards         int64
	MemoryMiB     int64
	Epoch         uint64
	PlanVersion   uint64
	AtMillis      int64
}

// PlanResult is the local authority's idempotent result for an applied plan.
type PlanResult struct {
	PlanID        string
	Region        string
	ReservationID string
	LeaseID       string
	Tenant        string
	Cards         int64
	MemoryMiB     int64
	Epoch         uint64
	PlanVersion   uint64
}

// ReleaseEvidence is one local lease's terminal release observation.
type ReleaseEvidence struct {
	PodGone          bool
	DeviceReleased   bool
	ObservedAtMillis int64
}

// LocalLease is one lease owned by a region-local authority.
type LocalLease struct {
	ID            string
	ReservationID string
	Tenant        string
	Cards         int64
	MemoryMiB     int64
	State         string
	Evidence      *ReleaseEvidence
}

// Errors returned by plan preparation, delivery, local lifecycle, and
// reconciliation.
var (
	ErrInvalidPlan          = errors.New("regional plan: invalid plan")
	ErrEpochMismatch        = errors.New("regional plan: region epoch mismatch")
	ErrStalePlan            = errors.New("regional plan: stale plan version")
	ErrPlanConflict         = errors.New("regional plan: conflicting plan identity")
	ErrInsufficientCapacity = errors.New("regional plan: insufficient local capacity")
	ErrUnknownLease         = errors.New("regional plan: unknown local lease")
	ErrEvidenceRequired     = errors.New("regional plan: terminal evidence required")
	ErrEvidenceConflict     = errors.New("regional plan: conflicting release evidence")
)

func validToken(label, value string) error {
	if value == "" || len(value) > 256 || value[0] == ' ' || value[len(value)-1] == ' ' {
		return fmt.Errorf("%w: %s is empty or has surrounding whitespace", ErrInvalidPlan, label)
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: %s must contain printable non-space ASCII characters", ErrInvalidPlan, label)
		}
	}
	return nil
}

func validatePlan(plan Plan) error {
	for _, field := range []struct{ name, value string }{
		{"plan id", plan.ID}, {"region", plan.Region}, {"reservation id", plan.ReservationID}, {"tenant", plan.Tenant},
	} {
		if err := validToken(field.name, field.value); err != nil {
			return err
		}
	}
	if plan.Cards < 0 || plan.MemoryMiB < 0 || (plan.Cards == 0 && plan.MemoryMiB == 0) {
		return fmt.Errorf("%w: plan resources must be non-negative and non-zero", ErrInvalidPlan)
	}
	if plan.Epoch == 0 || plan.PlanVersion == 0 || plan.AtMillis < 0 {
		return fmt.Errorf("%w: epoch and plan version must be positive and at_millis non-negative", ErrInvalidPlan)
	}
	return nil
}

func samePlan(left, right Plan) bool {
	return left.ID == right.ID && left.Region == right.Region &&
		left.ReservationID == right.ReservationID && left.Tenant == right.Tenant &&
		left.Cards == right.Cards && left.MemoryMiB == right.MemoryMiB &&
		left.Epoch == right.Epoch && left.PlanVersion == right.PlanVersion
}

// LocalAuthority is the region-local lease owner in the deterministic model.
// It applies fenced plans all-or-none and releases capacity only after terminal
// evidence.
type LocalAuthority struct {
	mu            sync.Mutex
	region        string
	epoch         uint64
	planVersion   uint64
	capacityCards int64
	capacityMem   int64
	usedCards     int64
	usedMem       int64
	leases        map[string]*LocalLease
	byReservation map[string]string
	results       map[string]PlanResult
	plans         map[string]Plan
}

// NewLocalAuthority creates a local authority with fixed regional capacity and
// a starting epoch. The authority starts with no leases.
func NewLocalAuthority(region string, cards, memoryMiB int64, epoch uint64) (*LocalAuthority, error) {
	if err := validToken("region", region); err != nil {
		return nil, err
	}
	if cards < 0 || memoryMiB < 0 || (cards == 0 && memoryMiB == 0) {
		return nil, fmt.Errorf("%w: capacity must be non-negative and non-zero", ErrInvalidPlan)
	}
	if epoch == 0 {
		return nil, fmt.Errorf("%w: epoch must be positive", ErrInvalidPlan)
	}
	return &LocalAuthority{
		region: region, epoch: epoch, capacityCards: cards, capacityMem: memoryMiB,
		leases: make(map[string]*LocalLease), byReservation: make(map[string]string),
		results: make(map[string]PlanResult), plans: make(map[string]Plan),
	}, nil
}

// Region returns the immutable region identity.
func (l *LocalAuthority) Region() string { return l.region }

// Epoch returns the current local epoch.
func (l *LocalAuthority) Epoch() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.epoch
}

// PlanVersion returns the latest accepted plan version.
func (l *LocalAuthority) PlanVersion() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.planVersion
}

// Free returns unused local cards and memory.
func (l *LocalAuthority) Free() (int64, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.capacityCards - l.usedCards, l.capacityMem - l.usedMem
}

// Leases returns a deterministic copy of local leases sorted by ID.
func (l *LocalAuthority) Leases() []LocalLease {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LocalLease, 0, len(l.leases))
	for _, lease := range l.leases {
		copied := *lease
		if lease.Evidence != nil {
			evidence := *lease.Evidence
			copied.Evidence = &evidence
		}
		out = append(out, copied)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// BumpEpoch raises the local epoch to fence stale plans from an old planner or
// leader. Existing leases stay held.
func (l *LocalAuthority) BumpEpoch(epoch uint64) error {
	if epoch == 0 {
		return fmt.Errorf("%w: epoch must be positive", ErrInvalidPlan)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if epoch <= l.epoch {
		return fmt.Errorf("%w: local epoch %d is not newer than %d", ErrEpochMismatch, epoch, l.epoch)
	}
	l.epoch = epoch
	return nil
}

// Apply validates and applies one plan all-or-none. Replaying an accepted plan
// ID with the same payload returns the stored result; reusing an ID with a
// different payload fails closed. A stale epoch or non-increasing plan version
// is rejected before capacity changes.
func (l *LocalAuthority) Apply(plan Plan) (PlanResult, error) {
	if err := validatePlan(plan); err != nil {
		return PlanResult{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if existing, ok := l.results[plan.ID]; ok {
		if samePlan(l.plans[plan.ID], plan) {
			return existing, nil
		}
		return PlanResult{}, fmt.Errorf("%w: plan %q payload differs", ErrPlanConflict, plan.ID)
	}
	if plan.Region != l.region {
		return PlanResult{}, fmt.Errorf("%w: plan region %q does not match local region %q", ErrInvalidPlan, plan.Region, l.region)
	}
	if plan.Epoch != l.epoch {
		return PlanResult{}, fmt.Errorf("%w: plan epoch %d, local epoch %d", ErrEpochMismatch, plan.Epoch, l.epoch)
	}
	if plan.PlanVersion <= l.planVersion {
		return PlanResult{}, fmt.Errorf("%w: plan %d is not newer than %d", ErrStalePlan, plan.PlanVersion, l.planVersion)
	}
	if existingLease, duplicate := l.byReservation[plan.ReservationID]; duplicate {
		return PlanResult{}, fmt.Errorf("%w: reservation %q already has lease %q", ErrPlanConflict, plan.ReservationID, existingLease)
	}
	leaseID := "lease:" + plan.Region + ":" + plan.ReservationID
	if err := validToken("lease id", leaseID); err != nil {
		return PlanResult{}, err
	}
	if plan.Cards > l.capacityCards-l.usedCards || plan.MemoryMiB > l.capacityMem-l.usedMem {
		return PlanResult{}, fmt.Errorf("%w: need %d cards/%d MiB, free %d/%d", ErrInsufficientCapacity,
			plan.Cards, plan.MemoryMiB, l.capacityCards-l.usedCards, l.capacityMem-l.usedMem)
	}
	if _, duplicate := l.leases[leaseID]; duplicate {
		return PlanResult{}, fmt.Errorf("%w: lease %q already exists", ErrPlanConflict, leaseID)
	}
	result := PlanResult{
		PlanID: plan.ID, Region: plan.Region, ReservationID: plan.ReservationID,
		LeaseID: leaseID, Tenant: plan.Tenant, Cards: plan.Cards, MemoryMiB: plan.MemoryMiB,
		Epoch: plan.Epoch, PlanVersion: plan.PlanVersion,
	}
	l.leases[leaseID] = &LocalLease{
		ID: leaseID, ReservationID: plan.ReservationID, Tenant: plan.Tenant,
		Cards: plan.Cards, MemoryMiB: plan.MemoryMiB, State: "active",
	}
	l.byReservation[plan.ReservationID] = leaseID
	l.results[plan.ID] = result
	l.plans[plan.ID] = plan
	l.usedCards += plan.Cards
	l.usedMem += plan.MemoryMiB
	l.planVersion = plan.PlanVersion
	return result, nil
}

// Release terminates one active local lease after both Pod-gone and
// device-release evidence are present. Repeated release with identical
// evidence is idempotent; capacity is returned once.
func (l *LocalAuthority) Release(leaseID string, evidence ReleaseEvidence) (LocalLease, error) {
	if leaseID == "" {
		return LocalLease{}, fmt.Errorf("%w: lease id is empty", ErrInvalidPlan)
	}
	if !evidence.PodGone || !evidence.DeviceReleased {
		return LocalLease{}, ErrEvidenceRequired
	}
	if evidence.ObservedAtMillis <= 0 {
		return LocalLease{}, fmt.Errorf("%w: evidence timestamp must be positive", ErrInvalidPlan)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	lease := l.leases[leaseID]
	if lease == nil {
		return LocalLease{}, fmt.Errorf("%w: %q", ErrUnknownLease, leaseID)
	}
	if lease.State == "released" {
		if lease.Evidence != nil && *lease.Evidence == evidence {
			copied := *lease
			leaseEvidence := *lease.Evidence
			copied.Evidence = &leaseEvidence
			return copied, nil
		}
		return LocalLease{}, fmt.Errorf("%w: lease %q already has different evidence", ErrEvidenceConflict, leaseID)
	}
	if lease.State != "active" {
		return LocalLease{}, fmt.Errorf("%w: lease %q is %q", ErrUnknownLease, leaseID, lease.State)
	}
	copiedEvidence := evidence
	lease.Evidence = &copiedEvidence
	lease.State = "released"
	l.usedCards -= lease.Cards
	l.usedMem -= lease.MemoryMiB
	out := *lease
	leaseEvidence := *lease.Evidence
	out.Evidence = &leaseEvidence
	return out, nil
}

// Report converts active local leases into a ledger reconciliation report at
// the local epoch in deterministic lease-ID order.
func (l *LocalAuthority) Report() capacityledger.RegionReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	report := capacityledger.RegionReport{Region: l.region, Epoch: l.epoch}
	active := make([]*LocalLease, 0, len(l.leases))
	for _, lease := range l.leases {
		if lease.State == "active" {
			active = append(active, lease)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].ID < active[j].ID })
	for _, lease := range active {
		report.Leases = append(report.Leases, capacityledger.LeaseObservation{
			ID: lease.ID, Tenant: lease.Tenant, Cards: lease.Cards, MemoryMiB: lease.MemoryMiB, State: "active",
		})
	}
	return report
}
