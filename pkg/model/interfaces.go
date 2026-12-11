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

// Executor is the Execute stage.
type Executor interface {
	Bind(pod Pod, placement Placement, nowMS int64) Lease
	Evict(leaseID, reason string, nowMS int64) bool
}

// LeaseManager is the Reclaim stage.
type LeaseManager interface {
	Acquire(pod Pod, placement Placement, nowMS int64) Lease
	Release(id string, state LeaseState, nowMS int64) (Lease, bool)
	Reclaim(nowMS, idleAfterMS int64) []Lease
}

// Evaluator is the Evaluate stage.
type Evaluator interface {
	Record(event Event)
	Metrics() Metrics
}
