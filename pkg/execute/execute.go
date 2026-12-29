// Package execute applies placements and releases.
package execute

import (
	"fmt"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Executor binds pods and releases their capacity on completion, eviction, or
// idle reclaim. Mutating methods serialize on an internal transaction mutex so
// multi-step operations (notably transactional preemption) cannot race a
// concurrent lifecycle transition and overwrite it during rollback.
type Executor struct {
	Directory *directory.Directory
	Leases    *lease.Manager
	Recorder  *evaluate.Recorder
	// RequireTerminalEvidence opts into strict release evidence for active
	// leases. The default false preserves legacy behavior. When true, Complete,
	// Abort for active leases, Evict, Tx.Evict, Reclaim, and idle expiry refuse
	// to terminalize an active lease or return directory capacity without
	// complete lease.TerminalEvidence. Pending leases keep their legacy
	// behavior. The *WithEvidence methods supply the evidence.
	RequireTerminalEvidence bool

	mu sync.Mutex
}

// Tx is a handle to an executor whose transaction mutex is held by
// Executor.WithTransaction. Methods on Tx mutate without re-acquiring the
// mutex; they must only be used inside the callback passed to WithTransaction.
type Tx struct {
	e         *Executor
	admitted  int
	reclaimed int
	events    []model.Event
}

// WithTransaction runs fn while holding the executor's transaction mutex.
// Every mutating Executor method takes the same mutex, so lifecycle work either
// completes before fn starts or blocks until fn finishes. Callers should use
// the supplied Tx for mutations inside fn instead of calling Executor methods,
// which would deadlock. Recorder counters and events from Tx mutations are
// buffered until fn succeeds so a rolled-back transaction leaves no eviction
// or admission accounting behind.
func (e *Executor) WithTransaction(fn func(*Tx) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	tx := &Tx{e: e}
	err := fn(tx)
	if err != nil {
		return err
	}
	tx.flush()
	return nil
}

func (tx *Tx) flush() {
	if tx.e == nil || tx.e.Recorder == nil {
		return
	}
	for i := 0; i < tx.admitted; i++ {
		tx.e.Recorder.Admitted()
	}
	for i := 0; i < tx.reclaimed; i++ {
		tx.e.Recorder.Reclaimed()
	}
	for _, event := range tx.events {
		tx.e.Recorder.Record(event)
	}
}

// Executor returns the underlying executor while the transaction lock is held.
// It is intended for read access to Directory, Leases, and Recorder inside a
// WithTransaction callback; mutations must still go through Tx or the
// directory/manager methods that do not re-enter Executor.
func (tx *Tx) Executor() *Executor { return tx.e }

// validCreatePod reports whether the pod fields satisfy the lease create
// preconditions. It must run before Directory.TryBind so an invalid pod cannot
// deduct directory capacity and then fail lease creation with a zero lease.
func validCreatePod(pod model.Pod) bool {
	return pod.ID != "" && pod.Slices >= 0 && pod.MemoryMiB >= 0 && pod.Priority >= 0 && pod.DeadlineMillis >= 0
}

// Bind applies a placement and opens an active lease inside a transaction.
func (tx *Tx) Bind(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	e := tx.e
	if nowMillis < 0 || !validCreatePod(pod) || !e.placementMatches(placement) {
		return model.Lease{}
	}
	if _, ok := e.Directory.TryBind(placement.CardID, pod); !ok {
		return model.Lease{}
	}
	l := e.Leases.Acquire(pod, placement, nowMillis)
	if l.ID == "" {
		// Defensive rollback: lease create rejected the pod after the directory
		// accepted it. Return the capacity and record no admission or event.
		e.Directory.Release(placement.CardID, pod)
		return model.Lease{}
	}
	tx.admitted++
	tx.events = append(tx.events, model.Event{Kind: "bind", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
}

// Evict releases an active lease and returns its capacity inside a transaction.
// When RequireTerminalEvidence is enabled, an active lease is rejected because
// Evict carries no evidence; use EvictWithEvidence instead.
func (tx *Tx) Evict(leaseID, reason string, nowMillis int64) bool {
	ok, err := tx.evictWithEvidence(leaseID, reason, nowMillis, nil)
	return err == nil && ok
}

// EvictWithEvidence releases an active lease only after checking complete
// TerminalEvidence, then returns its capacity inside a transaction. A rejected
// transition leaves the lease and directory unchanged.
func (tx *Tx) EvictWithEvidence(leaseID, reason string, nowMillis int64, evidence lease.TerminalEvidence) (bool, error) {
	return tx.evictWithEvidence(leaseID, reason, nowMillis, &evidence)
}

func (tx *Tx) evictWithEvidence(leaseID, reason string, nowMillis int64, evidence *lease.TerminalEvidence) (bool, error) {
	e := tx.e
	if err := e.rejectMissingTerminalEvidence(leaseID, evidence); err != nil {
		return false, err
	}
	var l model.Lease
	var err error
	if evidence != nil {
		l, err = e.Leases.ClaimWithEvidence(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, nowMillis, *evidence)
		if err != nil {
			return false, err
		}
	} else {
		var ok bool
		l, ok = e.Leases.Claim(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, nowMillis)
		if !ok {
			return false, fmt.Errorf("%w: lease %q cannot move to %s", lease.ErrInvalidTransition, leaseID, model.LeaseFailed)
		}
	}
	e.releaseCapacity(l)
	tx.reclaimed++
	tx.events = append(tx.events, model.Event{Kind: "evict", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: reason})
	return true, nil
}

// RestoreLeases replaces the in-memory lease set inside a transaction. It is
// the transactional rollback seam; the executor lock prevents concurrent
// lifecycle work from being overwritten by the restored snapshot.
func (tx *Tx) RestoreLeases(leases []model.Lease) error {
	return tx.e.Leases.Restore(leases)
}

// Reserve applies a placement and opens a pending lease inside a transaction.
// Rollback is the caller's responsibility while the transaction is still open,
// using Tx.Unreserve before returning an error.
func (tx *Tx) Reserve(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	if tx == nil || tx.e == nil {
		return model.Lease{}
	}
	l := tx.e.reserveLocked(pod, placement, nowMillis)
	if l.ID == "" {
		return model.Lease{}
	}
	tx.events = append(tx.events, model.Event{Kind: "reserve", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
}

// Unreserve releases a pending lease and returns its capacity inside a
// transaction.
func (tx *Tx) Unreserve(leaseID string, nowMillis int64) bool {
	if tx == nil || tx.e == nil {
		return false
	}
	l, ok := tx.e.unreserveLocked(leaseID, nowMillis)
	if !ok {
		return false
	}
	tx.events = append(tx.events, model.Event{Kind: "unreserve", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis})
	return true
}

// Bind applies a placement and opens an active lease. It is the direct path
// used when there is no separate Reserve/PreBind phase. Unknown cards and
// requests that exceed the current declared or measured free capacity return a
// zero Lease and do not mutate the directory.
func (e *Executor) Bind(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bindLocked(pod, placement, nowMillis)
}

func (e *Executor) bindLocked(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	if nowMillis < 0 || !validCreatePod(pod) || !e.placementMatches(placement) {
		return model.Lease{}
	}
	if _, ok := e.Directory.TryBind(placement.CardID, pod); !ok {
		return model.Lease{}
	}
	l := e.Leases.Acquire(pod, placement, nowMillis)
	if l.ID == "" {
		// Defensive rollback: lease create rejected the pod after the directory
		// accepted it. Return the capacity and record no admission or event.
		e.Directory.Release(placement.CardID, pod)
		return model.Lease{}
	}
	e.recordAdmitted()
	e.recordEvent(model.Event{Kind: "bind", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
}

// placementMatches rejects a placement whose node conflicts with the
// authoritative card node. Empty fields are tolerated for legacy callers that
// omit node on one side, matching the audit checker's rule.
func (e *Executor) placementMatches(placement model.Placement) bool {
	card, ok := e.Directory.Card(placement.CardID)
	if !ok {
		return false
	}
	return placement.Node == "" || card.Node == "" || placement.Node == card.Node
}

func (e *Executor) recordEvent(event model.Event) {
	if e != nil && e.Recorder != nil {
		e.Recorder.Record(event)
	}
}

func (e *Executor) recordAdmitted() {
	if e != nil && e.Recorder != nil {
		e.Recorder.Admitted()
	}
}

func (e *Executor) recordCompleted() {
	if e != nil && e.Recorder != nil {
		e.Recorder.Completed()
	}
}

func (e *Executor) recordReclaimed() {
	if e != nil && e.Recorder != nil {
		e.Recorder.Reclaimed()
	}
}

// Reserve applies a placement and opens a pending lease. The capacity is held
// until Activate or Unreserve. Unknown cards and requests that exceed the
// current declared or measured free capacity return a zero Lease.
func (e *Executor) Reserve(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	e.mu.Lock()
	defer e.mu.Unlock()
	l := e.reserveLocked(pod, placement, nowMillis)
	if l.ID == "" {
		return model.Lease{}
	}
	e.recordEvent(model.Event{Kind: "reserve", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
}

func (e *Executor) reserveLocked(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	if nowMillis < 0 || !validCreatePod(pod) || !e.placementMatches(placement) {
		return model.Lease{}
	}
	if _, ok := e.Directory.TryBind(placement.CardID, pod); !ok {
		return model.Lease{}
	}
	l := e.Leases.Reserve(pod, placement, nowMillis)
	if l.ID == "" {
		// Defensive rollback: see bindLocked.
		e.Directory.Release(placement.CardID, pod)
		return model.Lease{}
	}
	return l
}

// Activate moves a pending lease to active after PreBind succeeds. The capacity
// was already held by Reserve.
func (e *Executor) Activate(leaseID string, nowMillis int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.Leases.Activate(leaseID, nowMillis)
	if !ok {
		return false
	}
	e.recordEvent(model.Event{Kind: "activate", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis})
	return true
}

// ActivateAll promotes a group of pending leases atomically. If any lease is
// unknown, duplicated, or not pending, none are activated and the directory
// capacity remains reserved.
func (e *Executor) ActivateAll(leaseIDs []string, nowMillis int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	leases, ok := e.Leases.ActivateAll(leaseIDs, nowMillis)
	if !ok {
		return false
	}
	for _, l := range leases {
		e.recordEvent(model.Event{Kind: "activate", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis})
	}
	return true
}

// Unreserve releases a pending lease and returns its capacity. It is the
// rollback path when PreBind or Bind fails.
func (e *Executor) Unreserve(leaseID string, nowMillis int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.unreserveLocked(leaseID, nowMillis)
	if !ok {
		return false
	}
	e.recordEvent(model.Event{Kind: "unreserve", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis})
	return true
}

func (e *Executor) unreserveLocked(leaseID string, nowMillis int64) (model.Lease, bool) {
	l, ok := e.Leases.Claim(leaseID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, nowMillis)
	if !ok {
		return l, false
	}
	e.releaseCapacity(l)
	return l, true
}

// Abort releases an active or pending lease after a bind failure. It is the
// recovery path for a PreBind that succeeded and a Bind that failed. When
// RequireTerminalEvidence is enabled, an active or bound pending lease requires
// evidence through AbortWithEvidence; unbound pending leases keep their legacy
// no-evidence path.
func (e *Executor) Abort(leaseID, reason string, nowMillis int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	ok, err := e.abortLocked(leaseID, reason, nowMillis, nil)
	return err == nil && ok
}

// AbortWithEvidence releases an active or pending lease after checking
// TerminalEvidence for an active or bound pending lease. Unbound pending leases
// do not require evidence. A rejected operation leaves the lease and directory
// unchanged.
func (e *Executor) AbortWithEvidence(leaseID, reason string, nowMillis int64, evidence lease.TerminalEvidence) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.abortLocked(leaseID, reason, nowMillis, &evidence)
}

func (e *Executor) abortLocked(leaseID, reason string, nowMillis int64, evidence *lease.TerminalEvidence) (bool, error) {
	if err := e.rejectMissingTerminalEvidence(leaseID, evidence); err != nil {
		return false, err
	}
	allowed := []model.LeaseState{model.LeaseActive, model.LeasePending}
	var l model.Lease
	var err error
	if evidence != nil {
		l, err = e.Leases.ClaimWithEvidence(leaseID, allowed, model.LeaseFailed, nowMillis, *evidence)
		if err != nil {
			return false, err
		}
	} else {
		var ok bool
		l, ok = e.Leases.Claim(leaseID, allowed, model.LeaseFailed, nowMillis)
		if !ok {
			return false, fmt.Errorf("%w: lease %q cannot move to %s", lease.ErrInvalidTransition, leaseID, model.LeaseFailed)
		}
	}
	e.releaseCapacity(l)
	e.recordEvent(model.Event{Kind: "abort", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: reason})
	return true, nil
}

// Evict releases an active lease and returns its capacity. When
// RequireTerminalEvidence is enabled, an active lease is rejected because Evict
// carries no evidence; use EvictWithEvidence instead.
func (e *Executor) Evict(leaseID, reason string, nowMillis int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	ok, err := e.evictWithEvidenceLocked(leaseID, reason, nowMillis, nil)
	return err == nil && ok
}

// EvictWithEvidence releases an active lease only after checking complete
// TerminalEvidence, then returns its capacity. A rejected eviction leaves the
// lease and directory unchanged.
func (e *Executor) EvictWithEvidence(leaseID, reason string, nowMillis int64, evidence lease.TerminalEvidence) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.evictWithEvidenceLocked(leaseID, reason, nowMillis, &evidence)
}

func (e *Executor) evictWithEvidenceLocked(leaseID, reason string, nowMillis int64, evidence *lease.TerminalEvidence) (bool, error) {
	if err := e.rejectMissingTerminalEvidence(leaseID, evidence); err != nil {
		return false, err
	}
	var l model.Lease
	var err error
	if evidence != nil {
		l, err = e.Leases.ClaimWithEvidence(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, nowMillis, *evidence)
		if err != nil {
			return false, err
		}
	} else {
		var ok bool
		l, ok = e.Leases.Claim(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, nowMillis)
		if !ok {
			return false, fmt.Errorf("%w: lease %q cannot move to %s", lease.ErrInvalidTransition, leaseID, model.LeaseFailed)
		}
	}
	e.releaseCapacity(l)
	e.recordReclaimed()
	e.recordEvent(model.Event{Kind: "evict", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: reason})
	return true, nil
}

// Complete releases an active lease after a successful run. When
// RequireTerminalEvidence is enabled, an active lease is rejected because
// Complete carries no evidence; use CompleteWithEvidence instead.
func (e *Executor) Complete(leaseID string, nowMillis int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	ok, err := e.completeLocked(leaseID, nowMillis, nil)
	return err == nil && ok
}

// CompleteWithEvidence releases an active lease only after checking complete
// TerminalEvidence, then returns its capacity. A rejected completion leaves the
// lease and directory unchanged.
func (e *Executor) CompleteWithEvidence(leaseID string, nowMillis int64, evidence lease.TerminalEvidence) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.completeLocked(leaseID, nowMillis, &evidence)
}

func (e *Executor) completeLocked(leaseID string, nowMillis int64, evidence *lease.TerminalEvidence) (bool, error) {
	if err := e.rejectMissingTerminalEvidence(leaseID, evidence); err != nil {
		return false, err
	}
	var l model.Lease
	var err error
	if evidence != nil {
		l, err = e.Leases.ClaimWithEvidence(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, nowMillis, *evidence)
		if err != nil {
			return false, err
		}
	} else {
		var ok bool
		l, ok = e.Leases.Claim(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, nowMillis)
		if !ok {
			return false, fmt.Errorf("%w: lease %q cannot move to %s", lease.ErrInvalidTransition, leaseID, model.LeaseReleased)
		}
	}
	e.releaseCapacity(l)
	e.recordCompleted()
	return true, nil
}

// terminalEvidenceRequired reports whether strict evidence enforcement is
// active on the executor or its lease manager.
func (e *Executor) terminalEvidenceRequired() bool {
	if e.RequireTerminalEvidence {
		return true
	}
	return e.Leases != nil && e.Leases.RequireTerminalEvidence()
}

// rejectMissingTerminalEvidence rejects a legacy evidence-less terminal
// operation in strict mode before touching the lease or directory. Unbound
// pending leases do not require evidence.
func (e *Executor) rejectMissingTerminalEvidence(leaseID string, evidence *lease.TerminalEvidence) error {
	if evidence != nil || !e.terminalEvidenceRequired() {
		return nil
	}
	current, ok := e.Leases.Get(leaseID)
	if !ok {
		return fmt.Errorf("%w: %q", lease.ErrLeaseNotFound, leaseID)
	}
	if lease.RequiresTerminalEvidence(current) {
		return fmt.Errorf("%w: lease %q requires terminal evidence", lease.ErrTerminalEvidenceRequired, leaseID)
	}
	return nil
}

func (e *Executor) releaseCapacity(l model.Lease) {
	pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant, Sensitive: l.Sensitive}
	e.Directory.Release(l.Placement.CardID, pod)
}

// MarkActive records liveness for an active or pending lease. A runtime
// adapter should call it when the workload reports progress; without a caller,
// reclaim measures time since bind, not true idleness.
func (e *Executor) MarkActive(leaseID string, nowMillis int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Leases.MarkActive(leaseID, nowMillis)
}

// Reclaim expires leases idle for at least idleAfterMillis and returns their
// capacity to the directory in the same operation.
func (e *Executor) Reclaim(nowMillis, idleAfterMillis int64) []model.Lease {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reclaimLocked(nowMillis, idleAfterMillis)
}

func (e *Executor) reclaimLocked(nowMillis, idleAfterMillis int64) []model.Lease {
	var expired []model.Lease
	if e.terminalEvidenceRequired() {
		expired = e.Leases.ReclaimWithOptions(nowMillis, idleAfterMillis, lease.ReclaimOptions{SkipActive: true})
	} else {
		expired = e.Leases.Reclaim(nowMillis, idleAfterMillis)
	}
	for _, l := range expired {
		pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant, Sensitive: l.Sensitive}
		e.Directory.Release(l.Placement.CardID, pod)
		e.recordReclaimed()
		e.recordEvent(model.Event{Kind: "reclaim", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: "idle"})
	}
	return expired
}
