//go:build k8s

package kubescheduler

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// AdmissionClient is the remote lease lifecycle used by the adapter when the
// scheduler delegates lease ownership to the single-writer admission service.
// The client package implements these methods over the HTTP API.
type AdmissionClient interface {
	// ReservePod creates or replays a pending lease for pod on node/cardID.
	// requestID is the caller idempotency key for this reservation attempt.
	ReservePod(ctx context.Context, pod model.Pod, node, cardID, requestID string) (model.Lease, error)
	// ActivateLease moves the pending lease to active before bind.
	ActivateLease(ctx context.Context, leaseID string) (model.Lease, error)
	// AbortLease fails a pending or active lease after a failed bind or
	// unreserve. It is safe to call for both states.
	AbortLease(ctx context.Context, leaseID string) (model.Lease, error)
}

// requestIDFor builds a bounded deterministic idempotency key for one
// reservation attempt. Kubernetes UIDs are preferred; namespace/name is the
// fallback for synthetic objects. The card and scheduling timestamp let a
// later cycle retry reschedule while a same-cycle retry replays the lease.
func requestIDFor(podName string, cardID string, nowMillis int64) string {
	sum := sha256.Sum256([]byte(podName))
	return fmt.Sprintf("%x/%s/%d", sum[:8], cardID, nowMillis)
}
