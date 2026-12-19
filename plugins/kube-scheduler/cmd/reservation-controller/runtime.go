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
	CancelHold(ctx context.Context, booking reservation.Booking) error
}

// ClaimRuntime binds the reservation controller to the Kubernetes claim/Pod
// API through the shared claim preallocator.
type ClaimRuntime struct {
	Preallocator     *claim.Preallocator
	DefaultNamespace string
}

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
	if nowMillis > start {
		// A late/catch-up controller must not send a past scheduled start to
		// admission. Preserve the requested duration from the new start.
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

// CancelHold deletes an unallocated claim before its pending lease is
// unreserved. An allocated claim means a Pod may exist and is refused so the
// caller cannot release capacity before unprepare.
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
	if booking.ClaimUID != "" && string(existing.UID) != booking.ClaimUID {
		return fmt.Errorf("reservation cancel: claim %s/%s UID %q does not match booking %q", target.Namespace, target.ClaimName, existing.UID, booking.ClaimUID)
	}
	if existing.Status.Allocation != nil {
		return fmt.Errorf("reservation cancel: claim %s/%s is allocated; delete the Pod and wait for unprepare first", target.Namespace, target.ClaimName)
	}
	if err := r.Preallocator.Claims.Delete(ctx, target.ClaimName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("reservation cancel: delete claim %s/%s: %w", target.Namespace, target.ClaimName, err)
	}
	return nil
}

// EnsurePod creates/adopts the Pod at start and binds its actual UID.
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
