package regionalplan

import (
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/capacityledger"
)

// Controller models the global planner/ledger boundary over region-local
// authorities. It reserves quota and regional capacity in the ledger before
// delivery, settles after a local authority accepts a plan, compensates on
// known local rejection, and reconciles local reports without creating or
// terminating local leases itself.
type Controller struct {
	ledger *capacityledger.Coordinator
}

// NewController creates a controller with an empty capacity ledger.
func NewController() *Controller {
	return &Controller{ledger: capacityledger.NewCoordinator()}
}

// Ledger returns the underlying deterministic capacity/quota ledger.
func (c *Controller) Ledger() *capacityledger.Coordinator { return c.ledger }

// OpenRegion posts the opening capacity for a region in the ledger.
func (c *Controller) OpenRegion(region string, cards, memoryMiB, atMillis int64) error {
	return c.ledger.OpenRegion(region, cards, memoryMiB, atMillis)
}

// SetQuota posts opening tenant quota tokens in the ledger.
func (c *Controller) SetQuota(tenant string, cards, memoryMiB, atMillis int64) error {
	return c.ledger.SetQuota(tenant, cards, memoryMiB, atMillis)
}

// Prepare reserves ledger capacity and quota for one deterministic plan. The
// plan identity is derived from the region and reservation id.
func (c *Controller) Prepare(region, tenant, reservationID string, cards, memoryMiB int64, epoch, planVersion uint64, atMillis int64) (Plan, error) {
	plan := Plan{
		ID: "plan:" + region + ":" + reservationID, Region: region, ReservationID: reservationID,
		Tenant: tenant, Cards: cards, MemoryMiB: memoryMiB, Epoch: epoch, PlanVersion: planVersion, AtMillis: atMillis,
	}
	if err := validatePlan(plan); err != nil {
		return Plan{}, err
	}
	if err := validToken("lease id", "lease:"+region+":"+reservationID); err != nil {
		return Plan{}, err
	}
	if _, err := c.ledger.Reserve(region, tenant, reservationID, cards, memoryMiB, epoch, planVersion, atMillis); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// Deliver applies a prepared plan at the local authority. On known local
// rejection (stale epoch, stale plan, insufficient local capacity) the ledger
// reservation is compensated. On acceptance the ledger settles the
// reservation. A retry after a lost result is idempotent at both sides.
func (c *Controller) Deliver(plan Plan, local *LocalAuthority) (PlanResult, error) {
	if err := validatePlan(plan); err != nil {
		return PlanResult{}, err
	}
	if local == nil {
		return PlanResult{}, fmt.Errorf("%w: local authority is required", ErrInvalidPlan)
	}
	if local.Region() != plan.Region {
		return PlanResult{}, fmt.Errorf("%w: plan region %q does not match local region %q", ErrInvalidPlan, plan.Region, local.Region())
	}
	result, err := local.Apply(plan)
	if err != nil {
		if errors.Is(err, ErrPlanConflict) {
			return PlanResult{}, err
		}
		epoch, planVersion := c.currentFencing(plan)
		if _, compensateErr := c.ledger.Compensate(plan.Region, plan.ReservationID, epoch, planVersion, plan.AtMillis); compensateErr != nil {
			return PlanResult{}, errors.Join(err, fmt.Errorf("regional plan: compensate rejected plan: %w", compensateErr))
		}
		return PlanResult{}, err
	}
	epoch, planVersion := c.currentFencing(plan)
	if _, err := c.ledger.Settle(plan.Region, plan.ReservationID, result.LeaseID, epoch, planVersion, plan.AtMillis); err != nil {
		return result, fmt.Errorf("regional plan: settle local lease %q: %w", result.LeaseID, err)
	}
	return result, nil
}

// currentFencing returns the greater of the plan's fencing values and the
// ledger's current region epoch and plan version, so replaying a known local
// result after a recovery epoch bump can still settle or compensate.
func (c *Controller) currentFencing(plan Plan) (uint64, uint64) {
	epoch := plan.Epoch
	if current, ok := c.ledger.Ledger().RegionEpoch(plan.Region); ok && current > epoch {
		epoch = current
	}
	planVersion := plan.PlanVersion
	if current := c.ledger.Ledger().RegionPlanVersion(plan.Region); current > planVersion {
		planVersion = current
	}
	return epoch, planVersion
}

// Terminate releases one local lease with terminal evidence and records the
// release in the ledger. A retry with identical evidence is idempotent on both
// sides; conflicting evidence fails closed.
func (c *Controller) Terminate(local *LocalAuthority, leaseID string, evidence ReleaseEvidence, epoch, planVersion uint64, atMillis int64) (LocalLease, error) {
	if local == nil {
		return LocalLease{}, fmt.Errorf("%w: local authority is required", ErrInvalidPlan)
	}
	record, err := local.Release(leaseID, evidence)
	if err != nil {
		return LocalLease{}, err
	}
	if _, err := c.ledger.Release(local.Region(), leaseID, epoch, planVersion, atMillis); err != nil {
		return record, fmt.Errorf("regional plan: release ledger lease %q: %w", leaseID, err)
	}
	return record, nil
}

// SyncEpoch raises the ledger's region epoch to match a newer local epoch.
// Equal epochs are a no-op; a lower local epoch fails closed.
func (c *Controller) SyncEpoch(region string, epoch uint64) error {
	if epoch == 0 {
		return fmt.Errorf("%w: epoch must be positive", ErrInvalidPlan)
	}
	current, ok := c.ledger.Ledger().RegionEpoch(region)
	if !ok {
		return fmt.Errorf("regional plan: unknown region %q", region)
	}
	if epoch == current {
		return nil
	}
	if epoch < current {
		return fmt.Errorf("%w: local epoch %d is older than ledger epoch %d", ErrEpochMismatch, epoch, current)
	}
	if err := c.ledger.Ledger().AdvanceRegionEpoch(region, epoch); err != nil {
		return err
	}
	return nil
}

// Reconcile compares the local authority's active lease report with ledger
// positions and returns deterministic differences.
func (c *Controller) Reconcile(local *LocalAuthority) []capacityledger.Difference {
	if local == nil {
		return []capacityledger.Difference{{Kind: "invalid_region"}}
	}
	return c.ledger.Reconcile(local.Report())
}
