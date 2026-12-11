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

// Executor is the Execute and Reclaim stage. Reclaim expires idle leases and
// returns their capacity to the directory in one operation, so a caller cannot
// leave an expired lease holding memory.
type Executor interface {
	Bind(pod Pod, placement Placement, nowMillis int64) Lease
	Evict(leaseID, reason string, nowMillis int64) bool
	Reclaim(nowMillis, idleAfterMillis int64) []Lease
}

// LeaseManager stores leases and moves them between lifecycle states.
type LeaseManager interface {
	Acquire(pod Pod, placement Placement, nowMillis int64) Lease
	Release(id string, state LeaseState, nowMillis int64) (Lease, bool)
	Reclaim(nowMillis, idleAfterMillis int64) []Lease
}

// Evaluator is the Evaluate stage.
type Evaluator interface {
	Record(event Event)
	Metrics() Metrics
}
