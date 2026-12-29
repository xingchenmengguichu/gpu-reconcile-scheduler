package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// WorkloadRuntime turns a reservation hold into an exact DRA ResourceClaim and
// creates the Pod when the scheduled start is reached.
type WorkloadRuntime interface {
	AcquireHold(ctx context.Context, booking reservation.Booking, nowMillis int64) (reservation.HoldOutcome, error)
	EnsurePod(ctx context.Context, booking reservation.Booking, nowMillis int64) (string, error)
	ObservePod(ctx context.Context, booking reservation.Booking) (PodObservation, error)
	StopPod(ctx context.Context, booking reservation.Booking) error
	CancelHold(ctx context.Context, booking reservation.Booking) error
	DeleteClaim(ctx context.Context, booking reservation.Booking) error
	NodeReady(ctx context.Context, node string) (bool, error)
}

// PodObservation is the bounded Pod state the reservation lifecycle observes.
type PodObservation struct {
	Exists   bool
	UID      string
	Phase    string
	NodeName string
	Ready    bool
	Deleting bool
	Reason   string
}

// NodeGetter is the minimal node read surface used for readiness checks.
type NodeGetter interface {
	Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Node, error)
}

// ClaimRuntime binds the reservation controller to the Kubernetes claim/Pod
// API through the shared claim preallocator.
type ClaimRuntime struct {
	Preallocator     *claim.Preallocator
	DefaultNamespace string
	Nodes            NodeGetter
	// AllowedImages optionally restricts images accepted from the control
	// API. Empty keeps local/demo behavior; production charts should set it.
	AllowedImages []string
}

// requestFor validates a booking's managed workload fields and maps it to the
// claim preallocator request. It requires a non-empty pod image, checks the
// optional allowed image list and namespace match, and applies deterministic
// default claim/Pod names when the booking omitted them.
func (r *ClaimRuntime) requestFor(booking reservation.Booking) (claim.Request, error) {
	if r == nil || r.Preallocator == nil {
		return claim.Request{}, errors.New("reservation runtime is not configured")
	}
	if booking.EndMillis <= booking.StartMillis {
		return claim.Request{}, errors.New("reservation booking has an invalid window")
	}
	if booking.PodImage == "" {
		return claim.Request{}, errors.New("reservation booking has no pod_image for a managed workload")
	}
	if len(r.AllowedImages) > 0 {
		allowed := false
		for _, image := range r.AllowedImages {
			if image == booking.PodImage {
				allowed = true
				break
			}
		}
		if !allowed {
			return claim.Request{}, fmt.Errorf("reservation workload image %q is not in the allowed image list", booking.PodImage)
		}
	}
	namespace := booking.Namespace
	if namespace != "" && r.DefaultNamespace != "" && namespace != r.DefaultNamespace {
		return claim.Request{}, fmt.Errorf("reservation namespace %q does not match controller namespace %q", namespace, r.DefaultNamespace)
	}
	if namespace == "" {
		namespace = r.DefaultNamespace
	}
	if namespace == "" {
		namespace = "default"
	}
	claimName := booking.ClaimName
	if claimName == "" {
		claimName = reservation.DefaultReservationClaimName(booking.RequestID)
	}
	podName := booking.PodName
	if podName == "" {
		podName = claimName + "-pod"
	}
	tolerations := make([]corev1.Toleration, 0, len(booking.Tolerations))
	for _, item := range booking.Tolerations {
		tolerations = append(tolerations, corev1.Toleration{
			Key: item.Key, Operator: corev1.TolerationOperator(item.Operator),
			Value: item.Value, Effect: corev1.TaintEffect(item.Effect),
		})
	}
	return claim.Request{
		ID: booking.RequestID, Namespace: namespace, ClaimName: claimName, PodName: podName,
		Pod: booking.Pod, EarliestStartMillis: booking.StartMillis,
		DurationMillis: booking.EndMillis - booking.StartMillis,
		PodImage:       booking.PodImage, PodCommand: append([]string(nil), booking.PodCommand...),
		Tolerations: tolerations,
	}, nil
}

// targetFor resolves the exact node/card/pool/device target for a booking. A
// legacy combined pool/device identity is split when PoolID is empty; any
// missing placement, pool, or device field fails closed because managed holds
// require an exact target.
func (r *ClaimRuntime) targetFor(booking reservation.Booking, req claim.Request) (claim.Target, error) {
	pool := booking.PoolID
	device := booking.DeviceID
	if pool == "" {
		if parsedPool, parsedDevice, ok := model.ParseDeviceIdentity(device); ok && parsedPool != "" {
			pool, device = parsedPool, parsedDevice
		}
	}
	if pool == "" || device == "" || booking.Placement.Node == "" || booking.Placement.CardID == "" {
		return claim.Target{}, errors.New("reservation booking has no exact node/card/pool/device target")
	}
	return claim.Target{
		DriverName: r.Preallocator.DriverName, DeviceClassName: r.Preallocator.DeviceClassName,
		Namespace: req.Namespace, ClaimName: req.ClaimName, PodName: req.PodName,
		Node: booking.Placement.Node, PoolID: pool, CardID: booking.Placement.CardID,
		DeviceID: device, PartitionID: booking.PartitionID,
		AllocationID: booking.RequestID, LeaseID: booking.LeaseID,
		RequestedSlices: booking.Pod.Slices, RequestedMemoryMiB: booking.Pod.MemoryMiB,
		AttributeDomain: r.Preallocator.AttributeDomain, DeviceType: r.Preallocator.DeviceType,
	}, nil
}

// AcquireHold reserves the pending lease and creates/binds the exact claim.
func (r *ClaimRuntime) AcquireHold(ctx context.Context, booking reservation.Booking, nowMillis int64) (reservation.HoldOutcome, error) {
	req, err := r.requestFor(booking)
	if err != nil {
		return reservation.HoldOutcome{}, err
	}
	target, err := r.targetFor(booking, req)
	if err != nil {
		return reservation.HoldOutcome{}, err
	}
	start, end := booking.StartMillis, booking.EndMillis
	if booking.LeaseID == "" && nowMillis > start {
		// A late/catch-up controller creating a new hold must not send a past
		// scheduled start to admission. When recovering an existing lease,
		// keep the original window so idempotent replay matches the committed
		// request even after start has passed.
		end = nowMillis + (end - start)
		start = nowMillis
	}
	result, err := r.Preallocator.PreallocateTarget(ctx, req, target, start, end)
	if err != nil {
		return reservation.HoldOutcome{}, fmt.Errorf("reservation hold: %w", err)
	}
	return reservation.HoldOutcome{
		LeaseID: result.Lease.ID, LeaseState: result.Lease.State,
		ClaimName: result.Target.ClaimName, ClaimUID: string(result.Claim.UID),
		PodName: result.Target.PodName,
	}, nil
}

// CancelHold deletes an unallocated claim for a cancelled hold; the caller
// then unreserves its pending lease. An allocated claim means a Pod may exist
// and is refused so capacity is not released before unprepare. Deletion uses a
// UID precondition and verifies the booking UID or allocation/lease annotations
// when the booking UID was never persisted.
func (r *ClaimRuntime) CancelHold(ctx context.Context, booking reservation.Booking) error {
	if booking.ClaimName == "" {
		return nil
	}
	req, err := r.requestFor(booking)
	if err != nil {
		return err
	}
	target, err := r.targetFor(booking, req)
	if err != nil {
		return err
	}
	existing, err := r.Preallocator.Claims.Get(ctx, target.ClaimName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("reservation cancel: read claim %s/%s: %w", target.Namespace, target.ClaimName, err)
	}
	if booking.ClaimUID != "" {
		if string(existing.UID) != booking.ClaimUID {
			return fmt.Errorf("reservation cancel: claim %s/%s UID %q does not match booking %q", target.Namespace, target.ClaimName, existing.UID, booking.ClaimUID)
		}
	} else if err := bookingAnnotationsMatch("claim", target.ClaimName, existing.Annotations, booking); err != nil {
		return fmt.Errorf("reservation cancel: claim %s/%s: %w", target.Namespace, target.ClaimName, err)
	}
	if existing.Status.Allocation != nil {
		return fmt.Errorf("reservation cancel: claim %s/%s is allocated; delete the Pod and wait for unprepare first", target.Namespace, target.ClaimName)
	}
	uid := existing.UID
	if uid == "" {
		return fmt.Errorf("reservation cancel: claim %s/%s has no UID; refusing delete without a UID precondition", target.Namespace, target.ClaimName)
	}
	if err := r.Preallocator.Claims.Delete(ctx, target.ClaimName, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("reservation cancel: delete claim %s/%s: %w", target.Namespace, target.ClaimName, err)
	}
	return nil
}

// ObservePod reads the managed Pod's current phase, node assignment, and
// deletion state. A missing Pod is not an error.
func (r *ClaimRuntime) ObservePod(ctx context.Context, booking reservation.Booking) (PodObservation, error) {
	if r == nil || r.Preallocator == nil || r.Preallocator.Pods == nil {
		return PodObservation{}, errors.New("reservation runtime has no pod client")
	}
	if booking.PodName == "" {
		return PodObservation{}, nil
	}
	namespace := booking.Namespace
	if namespace == "" {
		namespace = r.DefaultNamespace
	}
	if namespace == "" {
		namespace = "default"
	}
	pod, err := r.Preallocator.Pods.Get(ctx, booking.PodName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return PodObservation{}, nil
		}
		return PodObservation{}, fmt.Errorf("observe pod %s/%s: %w", namespace, booking.PodName, err)
	}
	obs := PodObservation{
		Exists: true, UID: string(pod.UID), Phase: string(pod.Status.Phase),
		NodeName: pod.Spec.NodeName, Deleting: pod.DeletionTimestamp != nil,
		Reason: pod.Status.Reason,
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			obs.Ready = true
			break
		}
	}
	return obs, nil
}

// StopPod requests deletion of the managed Pod. Kubelet unprepare still owns
// the device lease; the controller waits for terminal evidence before release.
// It verifies Pod identity before deleting: a bound Pod UID must match, and a
// booking whose UID was not persisted before a crash must match the Pod's
// allocation/lease annotations. Any mismatch or missing identity fails closed
// without deleting the Pod so a same-name replacement is never removed.
func (r *ClaimRuntime) StopPod(ctx context.Context, booking reservation.Booking) error {
	if r == nil || r.Preallocator == nil || r.Preallocator.Pods == nil {
		return errors.New("reservation runtime has no pod client")
	}
	if booking.PodName == "" {
		if booking.PodUID != "" {
			return fmt.Errorf("stop pod: booking has pod UID %q without a pod name", booking.PodUID)
		}
		return nil
	}
	existing, err := r.Preallocator.Pods.Get(ctx, booking.PodName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("stop pod %s: read pod: %w", booking.PodName, err)
	}
	if booking.PodUID != "" {
		if string(existing.UID) != booking.PodUID {
			return fmt.Errorf("stop pod %s: pod UID %q does not match booking UID %q", booking.PodName, existing.UID, booking.PodUID)
		}
	} else if err := bookingAnnotationsMatch("pod", booking.PodName, existing.Annotations, booking); err != nil {
		return fmt.Errorf("stop pod %s: %w", booking.PodName, err)
	}
	uid := existing.UID
	if uid == "" {
		return fmt.Errorf("stop pod %s: pod has no UID; refusing delete without a UID precondition", booking.PodName)
	}
	if err := r.Preallocator.Pods.Delete(ctx, booking.PodName, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("stop pod %s: %w", booking.PodName, err)
	}
	return nil
}

// bookingAnnotationsMatch verifies the allocation and lease annotations that
// BuildResourceClaim/BuildPod write against the booking identity. It is used
// only when the booking object UID is empty (for example crash recovery before
// the UID was persisted) and fails closed on any missing or mismatched value.
func bookingAnnotationsMatch(kind, name string, annotations map[string]string, booking reservation.Booking) error {
	if booking.RequestID == "" || booking.LeaseID == "" {
		return fmt.Errorf("%s %s cannot be matched: booking has no allocation/lease identity", kind, name)
	}
	if got := annotations[claim.AnnotationAllocationID]; got != booking.RequestID {
		return fmt.Errorf("%s %s annotation %s=%q does not match booking allocation %q", kind, name, claim.AnnotationAllocationID, got, booking.RequestID)
	}
	if got := annotations[claim.AnnotationLeaseID]; got != booking.LeaseID {
		return fmt.Errorf("%s %s annotation %s=%q does not match booking lease %q", kind, name, claim.AnnotationLeaseID, got, booking.LeaseID)
	}
	return nil
}

// DeleteClaim removes the booking's exact ResourceClaim after the Pod is gone.
// It verifies the claim UID or annotation identity, refuses an allocated
// claim, and deletes with a UID precondition. It never releases an admission
// lease: an active lease must already be terminal with evidence, while a
// pending lease is unreserved separately by the caller.
func (r *ClaimRuntime) DeleteClaim(ctx context.Context, booking reservation.Booking) error {
	if r == nil || r.Preallocator == nil || r.Preallocator.Claims == nil {
		return errors.New("reservation runtime has no claim client")
	}
	if booking.ClaimName == "" {
		return nil
	}
	existing, err := r.Preallocator.Claims.Get(ctx, booking.ClaimName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("read claim %s: %w", booking.ClaimName, err)
	}
	if booking.ClaimUID != "" {
		if string(existing.UID) != booking.ClaimUID {
			return fmt.Errorf("claim %s UID %q does not match booking %q", booking.ClaimName, existing.UID, booking.ClaimUID)
		}
	} else if err := bookingAnnotationsMatch("claim", booking.ClaimName, existing.Annotations, booking); err != nil {
		return fmt.Errorf("claim %s: %w", booking.ClaimName, err)
	}
	if existing.Status.Allocation != nil {
		return fmt.Errorf("claim %s is allocated; wait for Pod removal and device unprepare before deletion", booking.ClaimName)
	}
	uid := existing.UID
	if uid == "" {
		return fmt.Errorf("claim %s has no UID; refusing delete without a UID precondition", booking.ClaimName)
	}
	if err := r.Preallocator.Claims.Delete(ctx, booking.ClaimName, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete claim %s: %w", booking.ClaimName, err)
	}
	return nil
}

// NodeReady reports whether the target node is schedulable and Ready. If no
// node client is configured (unit tests), it leaves the check to the caller.
func (r *ClaimRuntime) NodeReady(ctx context.Context, node string) (bool, error) {
	if r == nil || r.Nodes == nil || node == "" {
		return true, nil
	}
	existing, err := r.Nodes.Get(ctx, node, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("read node %s: %w", node, err)
	}
	if existing.Spec.Unschedulable {
		return false, nil
	}
	for _, condition := range existing.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue, nil
		}
	}
	return false, nil
}

// EnsurePod creates/adopts the Pod at start and binds its actual UID. It
// requires the booking's claim UID, lease ID, and claim name and delegates
// identity/template validation and UID binding to the preallocator.
func (r *ClaimRuntime) EnsurePod(ctx context.Context, booking reservation.Booking, _ int64) (string, error) {
	if booking.LeaseID == "" || booking.ClaimUID == "" || booking.ClaimName == "" {
		return "", errors.New("reservation booking has no bound claim identity")
	}
	req, err := r.requestFor(booking)
	if err != nil {
		return "", err
	}
	target, err := r.targetFor(booking, req)
	if err != nil {
		return "", err
	}
	pod, _, err := r.Preallocator.EnsurePod(ctx, req, target, booking.ClaimUID)
	if err != nil {
		return "", fmt.Errorf("reservation start pod: %w", err)
	}
	return string(pod.UID), nil
}
