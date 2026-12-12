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
// used when there is no separate Reserve/PreBind phase.
func (e *Executor) Bind(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	e.Directory.Bind(placement.CardID, pod)
	l := e.Leases.Acquire(pod, placement, nowMillis)
	e.Recorder.Admitted()
	e.Recorder.Record(model.Event{Kind: "bind", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
}

// Reserve applies a placement and opens a pending lease. The capacity is held
// until Activate or Unreserve.
func (e *Executor) Reserve(pod model.Pod, placement model.Placement, nowMillis int64) model.Lease {
	e.Directory.Bind(placement.CardID, pod)
	l := e.Leases.Reserve(pod, placement, nowMillis)
	e.Recorder.Record(model.Event{Kind: "reserve", PodID: pod.ID, CardID: placement.CardID, AtMillis: nowMillis})
	return l
}

// Activate moves a pending lease to active after PreBind succeeds. The capacity
// was already held by Reserve.
func (e *Executor) Activate(leaseID string, nowMillis int64) bool {
	l, ok := e.Leases.Activate(leaseID, nowMillis)
	if !ok {
		return false
	}
	e.Recorder.Record(model.Event{Kind: "activate", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis})
	return true
}

// Unreserve releases a pending lease and returns its capacity. It is the
// rollback path when PreBind or Bind fails.
func (e *Executor) Unreserve(leaseID string, nowMillis int64) bool {
	l, ok := e.Leases.Get(leaseID)
	if !ok || l.State != model.LeasePending {
		return false
	}
	pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant}
	e.Directory.Release(l.Placement.CardID, pod)
	e.Leases.Release(leaseID, model.LeaseFailed, nowMillis)
	e.Recorder.Record(model.Event{Kind: "unreserve", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis})
	return true
}

// Evict releases an active lease and returns its capacity.
func (e *Executor) Evict(leaseID, reason string, nowMillis int64) bool {
	l, ok := e.Leases.Get(leaseID)
	if !ok || l.State != model.LeaseActive {
		return false
	}
	pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant}
	e.Directory.Release(l.Placement.CardID, pod)
	e.Leases.Release(leaseID, model.LeaseFailed, nowMillis)
	e.Recorder.Reclaimed()
	e.Recorder.Record(model.Event{Kind: "evict", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: reason})
	return true
}

// Complete releases an active lease after a successful run.
func (e *Executor) Complete(leaseID string, nowMillis int64) bool {
	l, ok := e.Leases.Get(leaseID)
	if !ok || l.State != model.LeaseActive {
		return false
	}
	pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant}
	e.Directory.Release(l.Placement.CardID, pod)
	e.Leases.Release(leaseID, model.LeaseReleased, nowMillis)
	e.Recorder.Completed()
	return true
}

// Reclaim expires leases idle for at least idleAfterMillis and returns their
// capacity to the directory in the same operation.
func (e *Executor) Reclaim(nowMillis, idleAfterMillis int64) []model.Lease {
	expired := e.Leases.Reclaim(nowMillis, idleAfterMillis)
	for _, l := range expired {
		pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant}
		e.Directory.Release(l.Placement.CardID, pod)
		e.Recorder.Reclaimed()
		e.Recorder.Record(model.Event{Kind: "reclaim", PodID: l.PodID, CardID: l.Placement.CardID, AtMillis: nowMillis, Detail: "idle"})
	}
	return expired
}
