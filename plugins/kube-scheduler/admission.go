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
// The client package implements these methods over the HTTP API. Every call
// carries an idempotency key so an ambiguous retry replays the same operation
// instead of conflicting with the state it already committed.
type AdmissionClient interface {
	// ReservePod creates or replays a pending lease for pod on node/cardID.
	// requestID is the caller idempotency key for this reservation attempt.
	ReservePod(ctx context.Context, pod model.Pod, node, cardID, requestID string) (model.Lease, error)
	// ActivateLeaseWithRequestID moves the pending lease to active before bind.
	// Reusing requestID on retry replays the committed activation.
	ActivateLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error)
	// AbortLeaseWithRequestID fails a pending or active lease after a failed
	// bind or unreserve. It is safe to call for both states and replays the
	// committed abort when retried with the same requestID.
	AbortLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error)
}

// requestIDFor builds a bounded printable ASCII idempotency key for one
// reservation attempt. Kubernetes UIDs are preferred; namespace/name is the
// fallback for synthetic objects. Hashing the pod, node, card, and scheduling
// timestamp keeps the key deterministic within a cycle and within the
// admission service's 128-byte printable-ASCII constraint regardless of card
// ID length or characters.
func requestIDFor(podName, nodeName, cardID string, nowMillis int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", podName, nodeName, cardID, nowMillis)))
	return fmt.Sprintf("lease-%x", sum[:16])
}

// transitionRequestIDFor builds a bounded printable ASCII idempotency key for
// one lifecycle transition of leaseID. The transition kind is part of the key
// so activate and abort never collide, and deriving it from the lease ID makes
// a retry of the same transition reuse the same key across cycles.
func transitionRequestIDFor(kind, leaseID string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + leaseID))
	return fmt.Sprintf("%s-%x", kind, sum[:16])
}
