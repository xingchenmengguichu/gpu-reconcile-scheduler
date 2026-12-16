// Package execute applies placements and releases.
package execute

import (
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Executor binds pods and releases their capacity on completion, eviction, or
// idle reclaim.
type Executor struct {
	Directory *directory.Directory
	Leases    *lease.Manager
	Recorder  *evaluate.Recorder
}

// Bind applies a placement and opens an active lease. It is the direct path
// used when there is no separate Reserve/PreBind phase. Unknown cards and
// requests that exceed the current declared or measured free capacity return a
// zero Lease and do not mutate the directory.
func (e *Executor) Bind(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	if _, ok := e.Directory.TryBind(placement.CardID, pod); !ok {
		return model.Lease{}
	}
	l := e.Leases.Acquire(pod, placement, nowMillis)
	e.recordAdmitted()
	e.recordEvent(model.Event{Kind: "bind", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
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
	if _, ok := e.Directory.TryBind(placement.CardID, pod); !ok {
		return model.Lease{}
	}
	l := e.Leases.Reserve(pod, placement, nowMillis)
	e.recordEvent(model.Event{Kind: "reserve", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
}

// Activate moves a pending lease to active after PreBind succeeds. The capacity
// was already held by Reserve.
func (e *Executor) Activate(leaseID string, nowMillis int64) bool {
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
	l, ok := e.Leases.Claim(leaseID, []model.LeaseState{model.LeasePending}, model.LeaseFailed, nowMillis)
	if !ok {
		return false
	}
	e.releaseCapacity(l)
	e.recordEvent(model.Event{Kind: "unreserve", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis})
	return true
}

// Abort releases an active or pending lease after a bind failure. It is the
// recovery path for a PreBind that succeeded and a Bind that failed.
func (e *Executor) Abort(leaseID, reason string, nowMillis int64) bool {
	l, ok := e.Leases.Claim(leaseID,
		[]model.LeaseState{model.LeaseActive, model.LeasePending},
		model.LeaseFailed,
		nowMillis,
	)
	if !ok {
		return false
	}
	e.releaseCapacity(l)
	e.recordEvent(model.Event{Kind: "abort", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: reason})
	return true
}

// Evict releases an active lease and returns its capacity.
func (e *Executor) Evict(leaseID, reason string, nowMillis int64) bool {
	l, ok := e.Leases.Claim(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseFailed, nowMillis)
	if !ok {
		return false
	}
	e.releaseCapacity(l)
	e.recordReclaimed()
	e.recordEvent(model.Event{Kind: "evict", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: reason})
	return true
}

// Complete releases an active lease after a successful run.
func (e *Executor) Complete(leaseID string, nowMillis int64) bool {
	l, ok := e.Leases.Claim(leaseID, []model.LeaseState{model.LeaseActive}, model.LeaseReleased, nowMillis)
	if !ok {
		return false
	}
	e.releaseCapacity(l)
	e.recordCompleted()
	return true
}

func (e *Executor) releaseCapacity(l model.Lease) {
	pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant, Sensitive: l.Sensitive}
	e.Directory.Release(l.Placement.CardID, pod)
}

// MarkActive records liveness for an active or pending lease. A runtime
// adapter should call it when the workload reports progress; without a caller,
// reclaim measures time since bind, not true idleness.
func (e *Executor) MarkActive(leaseID string, nowMillis int64) bool {
	return e.Leases.MarkActive(leaseID, nowMillis)
}

// Reclaim expires leases idle for at least idleAfterMillis and returns their
// capacity to the directory in the same operation.
func (e *Executor) Reclaim(nowMillis, idleAfterMillis int64) []model.Lease {
	expired := e.Leases.Reclaim(nowMillis, idleAfterMillis)
	for _, l := range expired {
		pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant, Sensitive: l.Sensitive}
		e.Directory.Release(l.Placement.CardID, pod)
		e.recordReclaimed()
		e.recordEvent(model.Event{Kind: "reclaim", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: "idle"})
	}
	return expired
}
