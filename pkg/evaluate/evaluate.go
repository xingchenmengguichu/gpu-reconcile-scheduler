// Package evaluate records events and aggregate metrics.
package evaluate

import (
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Recorder is a thread-safe metrics recorder. The audit event buffer is
// bounded; a production adapter should forward events to a durable sink.
type Recorder struct {
	mu     sync.Mutex
	events []model.Event
	start  int
	m      model.Metrics
}

const maxEvents = 1024

// Record appends an audit event. The oldest event is dropped when the buffer
// is full. The buffer is a ring: once full, each record overwrites the oldest
// slot in O(1) instead of shifting the whole buffer.
func (r *Recorder) Record(e model.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) < maxEvents {
		r.events = append(r.events, e)
		return
	}
	r.events[r.start] = e
	r.start = (r.start + 1) % maxEvents
}

// Admitted increments the admitted counter.
func (r *Recorder) Admitted() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m.Admitted++
}

// Rejected increments the rejected counter.
func (r *Recorder) Rejected() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m.Rejected++
}

// StartupFailure increments the startup failure counter.
func (r *Recorder) StartupFailure() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m.StartupFailures++
}

// Completed increments the completed counter.
func (r *Recorder) Completed() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m.Completed++
}

// DeadlineMet increments the deadline counter.
func (r *Recorder) DeadlineMet() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m.DeadlineMet++
}

// Reclaimed increments the reclaimed counter.
func (r *Recorder) Reclaimed() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m.Reclaimed++
}

// AddGap adds to the observed reconciliation gap.
func (r *Recorder) AddGap(mib int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m.ReconcileGapMiB += mib
}

// Metrics returns a copy of the aggregate metrics.
func (r *Recorder) Metrics() model.Metrics {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m
}

// Events returns a copy of the audit events in chronological (oldest first)
// order. When the ring has wrapped, the logical order starts at the oldest
// retained slot.
func (r *Recorder) Events() []model.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(r.events)
	out := make([]model.Event, n)
	if n < maxEvents || r.start == 0 {
		copy(out, r.events)
		return out
	}
	copied := copy(out, r.events[r.start:])
	copy(out[copied:], r.events[:r.start])
	return out
}
