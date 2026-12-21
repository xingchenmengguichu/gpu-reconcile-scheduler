package preempt

import (
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

var (
	// ErrNotFeasible is returned when the supplied victim plan is not feasible.
	ErrNotFeasible = errors.New("preempt: plan is not feasible")
	// ErrInvalidPlacement is returned when the incoming placement does not match
	// the request card.
	ErrInvalidPlacement = errors.New("preempt: invalid incoming placement")
	// ErrInvalidVictim is returned when a planned victim is unknown, duplicated,
	// on another card, or not active.
	ErrInvalidVictim = errors.New("preempt: invalid victim")
)

// ExecutionError reports a failed transactional preemption after preflight
// succeeded. Evicted lists the victims that were evicted before the failure;
// the transaction attempts to restore them before returning.
type ExecutionError struct {
	Evicted     []string
	FailedLease string
	BindFailed  bool
	Cause       error
	RollbackErr error
}

func (e *ExecutionError) Error() string {
	if e == nil {
		return "preempt: execution failed"
	}
	rollback := "rollback ok"
	if e.RollbackErr != nil {
		rollback = fmt.Sprintf("rollback failed: %v", e.RollbackErr)
	}
	if e.BindFailed {
		return fmt.Sprintf("preempt: bind failed after evicting %v (%s): %v", e.Evicted, rollback, e.Cause)
	}
	return fmt.Sprintf("preempt: evict %q failed after evicting %v (%s): %v", e.FailedLease, e.Evicted, rollback, e.Cause)
}

// Unwrap exposes the underlying failure to errors.Is/As.
func (e *ExecutionError) Unwrap() error { return e.Cause }

// ExecutionResult is the result of a successful transactional preemption.
type ExecutionResult struct {
	Evicted []string
	LeaseID string
}

// ExecutionHooks lets an adapter inject the eviction and bind boundaries
// without making pkg/preempt depend on a Kubernetes client. The hooks run
// inside the executor transaction lock and receive its Tx handle: mutations
// must use tx.Evict/tx.Bind rather than Executor methods, which would deadlock.
// A nil hook uses the in-memory execute.Tx methods.
type ExecutionHooks struct {
	Evict func(tx *execute.Tx, leaseID string, nowMillis int64) bool
	Bind  func(tx *execute.Tx, pod model.Pod, placement model.Placement, nowMillis int64) model.Lease
}

// Execute applies a feasible VictimPlan transactionally against exec:
// preflight validates every victim, then evicts in plan order and binds the
// incoming pod. If an eviction or bind fails, already evicted capacity and
// lease state are restored and ExecutionError is returned. Callers can inject
// the local Kubernetes Eviction API HTTP adapter through NewEvictionHook or
// supply their own ExecutionHooks.Evict implementation; Execute itself does
// not call a cluster API and no real-cluster conformance is claimed.
func Execute(exec *execute.Executor, req Request, plan VictimPlan, placement model.Placement, nowMillis int64) (ExecutionResult, error) {
	return ExecuteWithHooks(exec, req, plan, placement, nowMillis, ExecutionHooks{})
}

// ExecuteWithHooks is Execute with injectable eviction/bind seams. The full
// preflight and mutation sequence holds the executor transaction lock, so a
// concurrent lifecycle transition cannot change a victim between validation
// and eviction or be overwritten by a rollback snapshot.
func ExecuteWithHooks(exec *execute.Executor, req Request, plan VictimPlan, placement model.Placement, nowMillis int64, hooks ExecutionHooks) (ExecutionResult, error) {
	if exec == nil {
		return ExecutionResult{}, fmt.Errorf("%w: executor is nil", ErrInvalidVictim)
	}
	var result ExecutionResult
	err := exec.WithTransaction(func(tx *execute.Tx) error {
		var runErr error
		result, runErr = executeLocked(tx, req, plan, placement, nowMillis, hooks)
		return runErr
	})
	if err != nil {
		return result, err
	}
	return result, nil
}

func executeLocked(tx *execute.Tx, req Request, plan VictimPlan, placement model.Placement, nowMillis int64, hooks ExecutionHooks) (ExecutionResult, error) {
	exec := tx.Executor()
	if exec.Directory == nil || exec.Leases == nil {
		return ExecutionResult{}, fmt.Errorf("%w: executor is incomplete", ErrInvalidVictim)
	}
	if !plan.Feasible {
		return ExecutionResult{}, fmt.Errorf("%w: %s", ErrNotFeasible, plan.Reason)
	}
	if placement.CardID == "" || (req.Card.ID != "" && placement.CardID != req.Card.ID) {
		return ExecutionResult{}, fmt.Errorf("%w: placement card %q does not match request card %q", ErrInvalidPlacement, placement.CardID, req.Card.ID)
	}
	card, ok := exec.Directory.Card(placement.CardID)
	if !ok {
		return ExecutionResult{}, fmt.Errorf("%w: card %q not found", ErrInvalidPlacement, placement.CardID)
	}
	if placement.Node != "" && card.Node != "" && placement.Node != card.Node {
		return ExecutionResult{}, fmt.Errorf("%w: placement node %q does not match card node %q", ErrInvalidPlacement, placement.Node, card.Node)
	}
	if card.MemoryMiB < 0 || card.SliceCount < 0 || card.UsedSlices < 0 ||
		card.UsedSlices > card.SliceCount || card.DeclaredFreeMiB < 0 || card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 ||
		card.DeclaredFreeMiB > card.MemoryMiB ||
		!validMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
		return ExecutionResult{}, fmt.Errorf("%w: card %q has invalid capacity", ErrInvalidPlacement, placement.CardID)
	}
	// The incoming pod must satisfy the same create preconditions as Plan so a
	// forged or stale plan cannot evict victims for a pod that can never bind.
	if req.Pod.ID == "" || req.Pod.Slices < 0 || req.Pod.MemoryMiB < 0 || req.Pod.Priority < 0 || req.Pod.DeadlineMillis < 0 {
		return ExecutionResult{}, fmt.Errorf("%w: incoming pod has invalid fields", ErrNotFeasible)
	}
	if err := req.FormPolicy.Validate(); err != nil {
		return ExecutionResult{}, fmt.Errorf("%w: %v", ErrNotFeasible, err)
	}
	if !validRequestClocks(req) {
		return ExecutionResult{}, fmt.Errorf("%w: request has an invalid clock", ErrNotFeasible)
	}

	byLease := make(map[string]Victim, len(req.Victims))
	for _, victim := range req.Victims {
		if _, duplicate := byLease[victim.LeaseID]; duplicate {
			return ExecutionResult{}, fmt.Errorf("%w: duplicate victim %q in request", ErrInvalidVictim, victim.LeaseID)
		}
		byLease[victim.LeaseID] = victim
	}
	seen := make(map[string]struct{}, len(plan.Order))
	leases := make([]model.Lease, 0, len(plan.Order))
	for _, leaseID := range plan.Order {
		if leaseID == "" {
			return ExecutionResult{}, fmt.Errorf("%w: empty victim lease id", ErrInvalidVictim)
		}
		if _, duplicate := seen[leaseID]; duplicate {
			return ExecutionResult{}, fmt.Errorf("%w: duplicate victim %q", ErrInvalidVictim, leaseID)
		}
		seen[leaseID] = struct{}{}
		victim, ok := byLease[leaseID]
		if !ok {
			return ExecutionResult{}, fmt.Errorf("%w: planned victim %q is not in the request", ErrInvalidVictim, leaseID)
		}
		if !validProtection(victim.Protection) {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q has unknown protection %q", ErrInvalidVictim, leaseID, victim.Protection)
		}
		if !validVictimClocks(req, victim) {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q has an invalid start clock", ErrInvalidVictim, leaseID)
		}
		if victim.Protection == ProtectionNever {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q is protected (never)", ErrInvalidVictim, leaseID)
		}
		if recentVictim(req, victim) {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q is still inside its minimum runtime", ErrInvalidVictim, leaseID)
		}
		if victim.CardID != "" && victim.CardID != placement.CardID {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q is on card %q, not %q", ErrInvalidVictim, leaseID, victim.CardID, placement.CardID)
		}
		if victim.MemoryMiB < 0 || victim.Slices < 0 {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q has negative resources", ErrInvalidVictim, leaseID)
		}
		lease, ok := exec.Leases.Get(leaseID)
		if !ok || lease.State != model.LeaseActive {
			return ExecutionResult{}, fmt.Errorf("%w: lease %q is not active", ErrInvalidVictim, leaseID)
		}
		if lease.Placement.CardID != placement.CardID {
			return ExecutionResult{}, fmt.Errorf("%w: lease %q is on card %q, not %q", ErrInvalidVictim, leaseID, lease.Placement.CardID, placement.CardID)
		}
		if lease.MemoryMiB < 0 || lease.Slices < 0 {
			return ExecutionResult{}, fmt.Errorf("%w: lease %q has negative resources", ErrInvalidVictim, leaseID)
		}
		if victim.PodID != lease.PodID || victim.Slices != lease.Slices || victim.MemoryMiB != lease.MemoryMiB {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q accounting does not match stored lease", ErrInvalidVictim, leaseID)
		}
		if victim.Priority != lease.Priority {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q priority does not match stored lease", ErrInvalidVictim, leaseID)
		}
		// Revalidate priority eligibility with the same legacy semantics as
		// Plan: an unspecified priority 0 preemptor (PrioritySet false) keeps
		// priority out of victim selection, while an explicit priority 0 or a
		// positive preemptor priority may only displace a strictly lower one.
		if (req.PrioritySet || req.Pod.Priority > 0) && lease.Priority >= req.Pod.Priority {
			return ExecutionResult{}, fmt.Errorf("%w: victim %q priority %d is not lower than preemptor priority %d", ErrInvalidVictim, leaseID, lease.Priority, req.Pod.Priority)
		}
		leases = append(leases, lease)
	}
	// Recompute post-eviction capacity from the actual stored leases and the
	// authoritative directory card rather than trusting caller-supplied values.
	var releasedMemory int64
	releasedSlices := 0
	for _, lease := range leases {
		if lease.MemoryMiB > card.MemoryMiB-releasedMemory {
			releasedMemory = card.MemoryMiB
		} else {
			releasedMemory += lease.MemoryMiB
		}
		if lease.Slices > card.SliceCount-releasedSlices {
			releasedSlices = card.SliceCount
		} else {
			releasedSlices += lease.Slices
		}
	}
	after := card
	if releasedMemory > after.MemoryMiB-after.MeasuredFreeMiB {
		after.MeasuredFreeMiB = after.MemoryMiB
	} else {
		after.MeasuredFreeMiB += releasedMemory
	}
	if releasedMemory > after.MemoryMiB-after.DeclaredFreeMiB {
		after.DeclaredFreeMiB = after.MemoryMiB
	} else {
		after.DeclaredFreeMiB += releasedMemory
	}
	if releasedMemory > after.MeasuredUsedMiB {
		after.MeasuredUsedMiB = 0
	} else {
		after.MeasuredUsedMiB -= releasedMemory
	}
	if releasedSlices > after.UsedSlices {
		after.UsedSlices = 0
	} else {
		after.UsedSlices -= releasedSlices
	}
	if decision := req.Gate.Check(req.Pod, after); !decision.Admit {
		return ExecutionResult{}, fmt.Errorf("%w: gate rejects after actual victim release: %s", ErrNotFeasible, decision.Reason)
	}
	if decision := (feasibility.Checker{FormPolicy: req.FormPolicy}).Check(req.Pod, after); !decision.Admit {
		return ExecutionResult{}, fmt.Errorf("%w: feasibility rejects after actual victim release: %s", ErrNotFeasible, decision.Reason)
	}

	beforeLeases := exec.Leases.Snapshot()
	evicted := make([]string, 0, len(plan.Order))
	evictedLeases := make([]model.Lease, 0, len(plan.Order))
	for i, leaseID := range plan.Order {
		ok := false
		if hooks.Evict != nil {
			ok = hooks.Evict(tx, leaseID, nowMillis)
		} else {
			ok = tx.Evict(leaseID, "preempt", nowMillis)
		}
		if !ok {
			rollbackErr := rollback(tx, evictedLeases, beforeLeases, nowMillis)
			return ExecutionResult{Evicted: evicted}, &ExecutionError{
				Evicted: evicted, FailedLease: leaseID, Cause: fmt.Errorf("evict returned false"), RollbackErr: rollbackErr,
			}
		}
		evicted = append(evicted, leaseID)
		evictedLeases = append(evictedLeases, leases[i])
	}

	var created model.Lease
	if hooks.Bind != nil {
		created = hooks.Bind(tx, req.Pod, placement, nowMillis)
	} else {
		created = tx.Bind(req.Pod, placement, nowMillis)
	}
	if created.ID == "" {
		rollbackErr := rollback(tx, evictedLeases, beforeLeases, nowMillis)
		return ExecutionResult{Evicted: evicted}, &ExecutionError{
			Evicted: evicted, BindFailed: true, Cause: fmt.Errorf("bind returned no lease"), RollbackErr: rollbackErr,
		}
	}
	return ExecutionResult{Evicted: evicted, LeaseID: created.ID}, nil
}

func rollback(tx *execute.Tx, evicted []model.Lease, beforeLeases []model.Lease, nowMillis int64) error {
	if len(evicted) == 0 {
		return nil
	}
	exec := tx.Executor()
	if err := tx.RestoreLeases(beforeLeases); err != nil {
		return fmt.Errorf("restore leases: %w", err)
	}
	for i := len(evicted) - 1; i >= 0; i-- {
		lease := evicted[i]
		pod := model.Pod{
			ID: lease.PodID, Slices: lease.Slices, MemoryMiB: lease.MemoryMiB,
			Tenant: lease.Tenant, Sensitive: lease.Sensitive,
		}
		if _, ok := exec.Directory.TryBind(lease.Placement.CardID, pod); !ok {
			return fmt.Errorf("restore directory capacity for lease %q on card %q", lease.ID, lease.Placement.CardID)
		}
		if exec.Recorder != nil {
			exec.Recorder.Record(model.Event{
				Kind: "preempt_rollback", PodID: lease.PodID, CardID: lease.Placement.CardID,
				AtMillis: nowMillis, Detail: "preempt rollback",
			})
		}
	}
	return nil
}
