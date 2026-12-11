// Package execute applies placements and releases.
package execute

import (
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Executor binds pods and evicts leases.
type Executor struct {
	Directory *directory.Directory
	Leases    *lease.Manager
	Recorder  *evaluate.Recorder
}

// Bind applies a placement and opens a lease.
func (e *Executor) Bind(pod model.Pod, placement model.Placement, nowMS int64) model.Lease {
	e.Directory.Bind(placement.CardID, pod)
	l := e.Leases.Acquire(pod, placement, nowMS)
	e.Recorder.Admitted()
	e.Recorder.Record(model.Event{Kind: "bind", PodID: pod.ID, CardID: placement.CardID, AtMS: nowMS})
	return l
}

// Evict releases a lease and its capacity.
func (e *Executor) Evict(leaseID, reason string, nowMS int64) bool {
	l, ok := e.Leases.Get(leaseID)
	if !ok || l.State != model.LeaseActive {
		return false
	}
	pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant}
	e.Directory.Release(l.Placement.CardID, pod)
	e.Leases.Release(leaseID, model.LeaseFailed, nowMS)
	e.Recorder.Reclaimed()
	e.Recorder.Record(model.Event{Kind: "evict", PodID: l.PodID, CardID: l.Placement.CardID, AtMS: nowMS, Detail: reason})
	return true
}

// Complete releases a lease after a successful run.
func (e *Executor) Complete(leaseID string, nowMS int64) bool {
	l, ok := e.Leases.Get(leaseID)
	if !ok || l.State != model.LeaseActive {
		return false
	}
	pod := model.Pod{ID: l.PodID, Slices: l.Slices, MemoryMiB: l.MemoryMiB, Tenant: l.Tenant}
	e.Directory.Release(l.Placement.CardID, pod)
	e.Leases.Release(leaseID, model.LeaseReleased, nowMS)
	e.Recorder.Completed()
	return true
}
