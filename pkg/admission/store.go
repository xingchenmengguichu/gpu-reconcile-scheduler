package admission

import (
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// LeaseStore is the admission-facing store contract. The file-backed
// *lease.Store and an external linearizable backend can both implement it.
type LeaseStore interface {
	Snapshot() (lease.Snapshot, error)
	LookupCreate(pod model.Pod, placement model.Placement, reserve bool, opts lease.CreateOptions) (model.Lease, bool, error)
	AdmitWithOptions(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, opts lease.CreateOptions) (model.Lease, bool, error)
	ReserveWithOptions(pod model.Pod, placement model.Placement, card model.Card, nowMillis int64, opts lease.CreateOptions) (model.Lease, bool, error)
	CompleteWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
	AbortWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
	ActivateWithOptions(leaseID string, nowMillis int64, opts lease.TransitionOptions) (model.Lease, bool, error)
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
