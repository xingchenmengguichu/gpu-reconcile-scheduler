package admission

import (
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// LeaseStore is the admission-facing store contract. Implementations must make
// each mutation linearizable and durable before reporting success, run
// LookupCreate/create callbacks under the same writer critical section as the
// mutation they validate, and preserve the lease sentinel errors (such as
// ErrConflict, ErrFenced, ErrStaleRevision, ErrCommitUncertain, and
// ErrOutcomeUnknown) so handlers and clients can classify failures.
type LeaseStore interface {
	// Snapshot returns a consistent journal epoch/revision and lease view.
	Snapshot() (lease.Snapshot, error)
	// LookupCreate resolves an idempotent create replay without mutating state
	// or requiring a card snapshot.
	LookupCreate(pod model.Pod, placement model.Placement, reserve bool, opts lease.CreateOptions) (model.Lease, bool, error)
	// AdmitWithOptions and ReserveWithOptions create an active or pending lease
	// respectively; the boolean reports an idempotent RequestID replay.
	AdmitWithOptions(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, opts lease.CreateOptions) (model.Lease, bool, error)
	ReserveWithOptions(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, opts lease.CreateOptions) (model.Lease, bool, error)
	CompleteWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
	AbortWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
	ActivateWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
	// ActivateWithCheck runs check inside the activation writer critical section.
	ActivateWithCheck(leaseID string, nowMillis int64, opts lease.TransitionOptions, check lease.ActivationCheck) (model.Lease, bool, error)
	UnreserveWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
	MarkActiveWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
	BindWithOptions(leaseID string, nowMillis int64, opts lease.BindOptions) (model.Lease, bool, error)
	Reclaim(nowMillis, idleAfterMillis int64) ([]model.Lease, error)
	CompactWithOptions(beforeMillis int64, opts lease.CompactOptions) (int, error)
	SetOperationTimeout(timeout time.Duration) error
	// SetRequireTerminalEvidence toggles strict release-evidence enforcement on
	// the store before admission serves reclaim/maintenance paths and persists
	// it when the backend supports durable policy. Errors must abort startup.
	SetRequireTerminalEvidence(require bool) error
	CheckWritable() error
	CheckWritableWithin(timeout time.Duration) error
	Epoch() uint64
	Revision() uint64
}

// LiveLeaseStore is the optional live-only read capability used by
// GET /live-leases. Implementations must apply the same journal reload,
// fencing, and revision consistency as Snapshot while returning only pending
// and active leases sorted by ID. Stores without this capability fall back to
// Snapshot.
type LiveLeaseStore interface {
	LiveLeases() ([]model.Lease, error)
}

// SelectionStore is the optional atomic select-and-reserve capability used by
// POST /reserve-selection. Implementations must run the selection callback and
// pending-lease creation in one writer critical section, resolve RequestID and
// AllocationID replays before the callback, and persist the pending lease with
// the same revision, fencing, and durability rules as explicit creates. Stores
// without this capability reject selection requests with 503.
type SelectionStore interface {
	ReserveSelectionWithOptions(pod model.Pod, nowMillis int64, opts lease.SelectionOptions) (model.Lease, bool, error)
}
