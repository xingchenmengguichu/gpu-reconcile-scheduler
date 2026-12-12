// Package model defines the seven stage interfaces.
package model

// Directory is the Observe stage.
type Directory interface {
	Snapshot() Snapshot
	Card(id string) (Card, bool)
}

// Reconciler is the Reconcile stage.
type Reconciler interface {
	Check(pod Pod, card Card) Decision
}

// Feasibility is the Feasibility stage.
type Feasibility interface {
	Fits(pod Pod, card Card) bool
}

// Scorer is the Score stage.
type Scorer interface {
	Score(pod Pod, card Card) float64
}

// Executor is the Execute and Reclaim stage. Reserve holds capacity with a
// pending lease; Activate moves it to active after PreBind; Unreserve rolls a
// pending lease back. Reclaim expires idle leases and returns their capacity in
// one operation.
type Executor interface {
	Bind(pod Pod, placement Placement, nowMillis int64) Lease
	Reserve(pod Pod, placement Placement, nowMillis int64) Lease
	Activate(leaseID string, nowMillis int64) bool
	Unreserve(leaseID string, nowMillis int64) bool
	Evict(leaseID, reason string, nowMillis int64) bool
	Reclaim(nowMillis, idleAfterMillis int64) []Lease
}

// LeaseManager stores leases and moves them between lifecycle states.
type LeaseManager interface {
	Acquire(pod Pod, placement Placement, nowMillis int64) Lease
	// Release changes the lease record only; it does not return directory
	// capacity. Use the Executor's Unreserve, Evict, or Complete path when the
	// capacity must be returned.
	Release(id string, state LeaseState, nowMillis int64) (Lease, bool)
	Reclaim(nowMillis, idleAfterMillis int64) []Lease
}

// Evaluator is the Evaluate stage.
type Evaluator interface {
	Record(event Event)
	Metrics() Metrics
}
