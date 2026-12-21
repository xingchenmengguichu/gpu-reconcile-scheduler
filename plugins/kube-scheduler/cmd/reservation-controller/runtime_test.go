package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/placement"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reservation"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/plugins/kube-scheduler/claim"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type runtimeClaims struct {
	claims map[string]*resourceapi.ResourceClaim
}

func (c *runtimeClaims) Create(_ context.Context, claim *resourceapi.ResourceClaim, _ metav1.CreateOptions) (*resourceapi.ResourceClaim, error) {
	if _, ok := c.claims[claim.Name]; ok {
		return nil, apierrors.NewAlreadyExists(resourceapi.Resource("resourceclaims"), claim.Name)
	}
	copy := claim.DeepCopy()
	copy.UID = types.UID("claim-uid-" + claim.Name)
	c.claims[claim.Name] = copy
	return copy.DeepCopy(), nil
}

func (c *runtimeClaims) Get(_ context.Context, name string, _ metav1.GetOptions) (*resourceapi.ResourceClaim, error) {
	claim, ok := c.claims[name]
	if !ok {
		return nil, apierrors.NewNotFound(resourceapi.Resource("resourceclaims"), name)
	}
	return claim.DeepCopy(), nil
}

func (c *runtimeClaims) Delete(_ context.Context, name string, _ metav1.DeleteOptions) error {
	delete(c.claims, name)
	return nil
}

type runtimePods struct {
	pods map[string]*corev1.Pod
}

func (p *runtimePods) Create(_ context.Context, pod *corev1.Pod, _ metav1.CreateOptions) (*corev1.Pod, error) {
	if _, ok := p.pods[pod.Name]; ok {
		return nil, apierrors.NewAlreadyExists(corev1.Resource("pods"), pod.Name)
	}
	copy := pod.DeepCopy()
	copy.UID = types.UID("pod-uid-" + pod.Name)
	// Model the scheduler assigning the exact node before kubelet prepare.
	copy.Spec.NodeName = "node-a"
	copy.Status.Phase = corev1.PodPending
	p.pods[pod.Name] = copy
	return copy.DeepCopy(), nil
}

func (p *runtimePods) Get(_ context.Context, name string, _ metav1.GetOptions) (*corev1.Pod, error) {
	pod, ok := p.pods[name]
	if !ok {
		return nil, apierrors.NewNotFound(corev1.Resource("pods"), name)
	}
	return pod.DeepCopy(), nil
}

func (p *runtimePods) Delete(_ context.Context, name string, _ metav1.DeleteOptions) error {
	delete(p.pods, name)
	return nil
}

func TestControllerCreatesClaimAtHoldAndPodAtStart(t *testing.T) {
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshotPath, telemetry.Card{
		ID: "node-a/card-0", Node: "node-a", Form: "whole", SliceCount: 1,
		MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0, SampledAtMillis: 1000,
	})
	var nowValue int64 = 1000
	card := model.Card{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store, Gate: reconcile.Gate{MaxAgeMillis: 100_000},
		Checker: feasibility.Checker{}, Cards: staticCards{cards: []model.Card{card}},
		Devices: admission.StaticDeviceSource{{
			PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0", Slices: 1, MemoryMiB: 4096,
		}},
		Now: func() int64 { return nowValue },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	defer server.Close()
	client, err := admissionclient.New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	queuePath := filepath.Join(dir, "reservations.json")
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddRequest(reservation.Request{
		ID: "r1", Namespace: "default", PodImage: "dra-workload:e2e",
		Pod:                 model.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
	}); err != nil {
		t.Fatal(err)
	}
	claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{}}
	pods := &runtimePods{pods: map[string]*corev1.Pod{}}
	prealloc := &claim.Preallocator{
		Admission: client, Claims: claims, Pods: pods,
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
	}
	ctrl := &Controller{
		QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
		SnapshotPath:     snapshotPath,
		Gate:             reconcile.Gate{MaxAgeMillis: 10_000},
		Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
		Devices: []placement.Device{{
			PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0",
			CapacitySlices: 1, CapacityMemoryMiB: 4096, Healthy: true,
		}},
		Runtime: &ClaimRuntime{Preallocator: prealloc, DefaultNamespace: "default"},
	}
	ctx := context.Background()
	if _, err := ctrl.Reconcile(ctx, 1000, client); err != nil {
		t.Fatal(err)
	}
	// Hold window: lease + exact claim exist, bound claim UID, no Pod yet.
	nowValue = 1500
	if _, err := ctrl.Reconcile(ctx, 1500, client); err != nil {
		t.Fatal(err)
	}
	booking := qOrFatal(t, queuePath).Bookings()[0]
	if booking.State != "held" || booking.LeaseID == "" || booking.ClaimName == "" || booking.ClaimUID == "" || booking.PodName == "" || booking.PodUID != "" {
		t.Fatalf("held booking = %+v", booking)
	}
	if len(pods.pods) != 0 {
		t.Fatalf("pod created before start: %+v", pods.pods)
	}
	claimObj, ok := claims.claims[booking.ClaimName]
	if !ok {
		t.Fatalf("claim %q not created", booking.ClaimName)
	}
	if string(claimObj.UID) != booking.ClaimUID || claimObj.Annotations[claim.AnnotationAllocationID] != "r1" {
		t.Fatalf("claim identity/annotations = %+v", claimObj)
	}
	leases, err := client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatalf("leases = %+v err=%v", leases, err)
	}
	heldLease := leases[0]
	if heldLease.State != model.LeasePending || heldLease.Source != "reservation" ||
		heldLease.AllocationID != "r1" || heldLease.ClaimUID != booking.ClaimUID ||
		heldLease.ClaimID != "default/"+booking.ClaimName || heldLease.PodUID != "" {
		t.Fatalf("held lease = %+v", heldLease)
	}
	// Start: Pod is created and the actual Pod UID is bound before activation.
	nowValue = 2000
	if _, err := ctrl.Reconcile(ctx, 2000, client); err != nil {
		t.Fatal(err)
	}
	booking = qOrFatal(t, queuePath).Bookings()[0]
	if booking.State != "active" || booking.PodUID == "" {
		t.Fatalf("active booking = %+v", booking)
	}
	if _, ok := pods.pods[booking.PodName]; !ok {
		t.Fatalf("pod %q not created at start", booking.PodName)
	}
	leases, err = client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive ||
		leases[0].PodUID != booking.PodUID || leases[0].ClaimUID != booking.ClaimUID {
		t.Fatalf("active lease = %+v err=%v", leases, err)
	}
	if booking.PodImage != "dra-workload:e2e" {
		t.Fatalf("booking image = %q", booking.PodImage)
	}
	// Repeating the tick is idempotent: same Pod UID, no duplicate Pod/claim.
	if _, err := ctrl.Reconcile(ctx, 2000, client); err != nil {
		t.Fatal(err)
	}
	reloaded := qOrFatal(t, queuePath).Bookings()[0]
	if reloaded.PodUID != booking.PodUID || len(pods.pods) != 1 || len(claims.claims) != 1 {
		t.Fatalf("repeat tick duplicated resources: booking=%+v pods=%d claims=%d", reloaded, len(pods.pods), len(claims.claims))
	}
}

type runtimeTestEnv struct {
	now       *int64
	queuePath string
	client    *admissionclient.Client
	claims    *runtimeClaims
	pods      *runtimePods
	prealloc  *claim.Preallocator
	ctrl      *Controller
}

func newRuntimeTestEnv(t *testing.T, req reservation.Request) *runtimeTestEnv {
	t.Helper()
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, "snapshot.json")
	writeSnapshot(t, snapshotPath, telemetry.Card{
		ID: "node-a/card-0", Node: "node-a", Form: "whole", SliceCount: 1,
		MemoryMiB: 4096, FreeMiB: 4096, UsedMiB: 0, SampledAtMillis: 1000,
	})
	now := int64(1000)
	card := model.Card{
		ID: "node-a/card-0", Node: "node-a", Form: model.FormWhole,
		SliceCount: 1, MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredAtMillis: 1000,
	}
	store, err := lease.OpenStore(filepath.Join(dir, "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store, Gate: reconcile.Gate{MaxAgeMillis: 100_000},
		Checker: feasibility.Checker{}, Cards: staticCards{cards: []model.Card{card}},
		Devices: admission.StaticDeviceSource{{
			PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0", Slices: 1, MemoryMiB: 4096,
		}},
		Now: func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	client, err := admissionclient.New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	queuePath := filepath.Join(dir, "reservations.json")
	q, err := reservation.NewQueue(queuePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddRequest(req); err != nil {
		t.Fatal(err)
	}
	claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{}}
	pods := &runtimePods{pods: map[string]*corev1.Pod{}}
	prealloc := &claim.Preallocator{
		Admission: client, Claims: claims, Pods: pods,
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
	}
	ctrl := &Controller{
		QueueFile: queuePath, NotificationFile: filepath.Join(dir, "notifications.json"),
		SnapshotPath:     snapshotPath,
		Gate:             reconcile.Gate{MaxAgeMillis: 10_000},
		Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
		Devices: []placement.Device{{
			PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0",
			CapacitySlices: 1, CapacityMemoryMiB: 4096, Healthy: true,
		}},
		Runtime: &ClaimRuntime{Preallocator: prealloc, DefaultNamespace: "default"},
	}
	return &runtimeTestEnv{now: &now, queuePath: queuePath, client: client, claims: claims, pods: pods, prealloc: prealloc, ctrl: ctrl}
}

func TestControllerActiveCancelWaitsForUnprepareAndCleansClaim(t *testing.T) {
	req := reservation.Request{
		ID: "r1", Namespace: "default", PodImage: "dra-workload:e2e",
		Pod:                 model.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
	}
	env := newRuntimeTestEnv(t, req)
	ctx := context.Background()
	for _, now := range []int64{1000, 1500, 2000} {
		*env.now = now
		if _, err := env.ctrl.Reconcile(ctx, now, env.client); err != nil {
			t.Fatalf("reconcile %d: %v", now, err)
		}
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "active" || len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
		t.Fatalf("precondition active booking=%+v pods=%d claims=%d", booking, len(env.pods.pods), len(env.claims.claims))
	}
	if err := env.ctrl.Cancel(ctx, "r1", 2010, env.client); err != nil {
		t.Fatalf("cancel active: %v", err)
	}
	if len(env.pods.pods) != 0 {
		t.Fatalf("active cancel did not delete Pod: %+v", env.pods.pods)
	}
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "cancelling" {
		t.Fatalf("state after active cancel = %q, want cancelling", booking.State)
	}
	*env.now = 2020
	if _, err := env.ctrl.Reconcile(ctx, 2020, env.client); err != nil {
		t.Fatal(err)
	}
	if leases, err := env.client.StatusLeases(ctx); err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("lease before unprepare = %+v err=%v, want active", leases, err)
	}
	if len(env.claims.claims) != 1 {
		t.Fatal("claim was removed before unprepare")
	}
	// Kubelet unprepare completes the active lease; the next tick cleans up.
	if _, err := env.client.CompleteWithRequestID(ctx, booking.LeaseID, "test-unprepare"); err != nil {
		t.Fatal(err)
	}
	*env.now = 2030
	if _, err := env.ctrl.Reconcile(ctx, 2030, env.client); err != nil {
		t.Fatal(err)
	}
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 0 || reloaded.Bookings()[0].State != "cancelled" {
		t.Fatalf("post-unprepare queue requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	if len(env.claims.claims) != 0 {
		t.Fatalf("claim leaked after cancellation: %+v", env.claims.claims)
	}
}

func TestControllerRecoversCrashBeforeQueueSave(t *testing.T) {
	req := reservation.Request{
		ID: "r1", Namespace: "default", PodImage: "dra-workload:e2e",
		Pod:                 model.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
	}
	env := newRuntimeTestEnv(t, req)
	ctx := context.Background()
	*env.now = 1000
	claimName := reservation.DefaultReservationClaimName("r1")
	target := claim.Target{
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
		Namespace: "default", ClaimName: claimName, PodName: claimName + "-pod",
		Node: "node-a", PoolID: "node-a", CardID: "node-a/card-0", DeviceID: "gpu-0",
		AllocationID: "r1", RequestedSlices: 1, RequestedMemoryMiB: 4096,
	}
	if _, err := env.prealloc.PreallocateTarget(ctx, claim.Request{
		ID: "r1", Namespace: "default", ClaimName: claimName, PodName: claimName + "-pod",
		Pod:                 model.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		EarliestStartMillis: 2000, DurationMillis: 3000, PodImage: "dra-workload:e2e",
	}, target, 2000, 5000); err != nil {
		t.Fatal(err)
	}
	if len(env.claims.claims) != 1 {
		t.Fatal("setup did not create claim")
	}
	*env.now = 1500
	if _, err := env.ctrl.Reconcile(ctx, 1500, env.client); err != nil {
		t.Fatalf("recover reconcile 1500: %v", err)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "held" || booking.LeaseID == "" || booking.ClaimUID == "" || booking.ClaimName != claimName {
		t.Fatalf("recovered booking=%+v", booking)
	}
	if len(env.claims.claims) != 1 || len(env.pods.pods) != 0 {
		t.Fatalf("recovery duplicated resources claims=%d pods=%d", len(env.claims.claims), len(env.pods.pods))
	}
	// Recover after the original scheduled start has already passed; the
	// admission replay must accept the committed window rather than reject it
	// as a new past-window create.
	*env.now = 2100
	if _, err := env.ctrl.Reconcile(ctx, 2100, env.client); err != nil {
		t.Fatalf("recover reconcile 2100: %v", err)
	}
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "active" || len(env.pods.pods) != 1 {
		t.Fatalf("recovered start booking=%+v pods=%d", booking, len(env.pods.pods))
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive || leases[0].PodUID != booking.PodUID {
		t.Fatalf("recovered lease=%+v err=%v", leases, err)
	}
}

func TestControllerDoesNotReleaseClaimWhenLeaseTerminalizesWhilePodLive(t *testing.T) {
	req := reservation.Request{
		ID: "r1", Namespace: "default", PodImage: "dra-workload:e2e",
		Pod:                 model.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
	}
	env := newRuntimeTestEnv(t, req)
	ctx := context.Background()
	for _, now := range []int64{1000, 1500, 2000} {
		*env.now = now
		if _, err := env.ctrl.Reconcile(ctx, now, env.client); err != nil {
			t.Fatal(err)
		}
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "active" {
		t.Fatalf("booking=%+v", booking)
	}
	// External completion while the Pod is still live must fail closed.
	if _, err := env.client.CompleteWithRequestID(ctx, booking.LeaseID, "external-complete"); err != nil {
		t.Fatal(err)
	}
	*env.now = 2100
	if _, err := env.ctrl.Reconcile(ctx, 2100, env.client); err != nil {
		t.Fatal(err)
	}
	reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != "active" || len(env.claims.claims) != 1 {
		t.Fatalf("live Pod lost claim/completion state: booking=%+v claims=%d", reloaded, len(env.claims.claims))
	}
}

func TestControllerAdoptsUserCreatedPodReferencingPreallocatedClaim(t *testing.T) {
	req := reservation.Request{
		ID: "r1", Namespace: "default", ClaimName: "user-claim-1", PodName: "user-pod-1",
		PodImage:            "dra-workload:e2e",
		Pod:                 model.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
	}
	env := newRuntimeTestEnv(t, req)
	ctx := context.Background()
	*env.now = 1000
	if _, err := env.ctrl.Reconcile(ctx, 1000, env.client); err != nil {
		t.Fatal(err)
	}
	*env.now = 1500
	if _, err := env.ctrl.Reconcile(ctx, 1500, env.client); err != nil {
		t.Fatal(err)
	}
	if _, ok := env.claims.claims["user-claim-1"]; !ok {
		t.Fatalf("hold did not create user-claim-1: %+v", env.claims.claims)
	}
	if len(env.pods.pods) != 0 {
		t.Fatal("controller created Pod before start")
	}
	claimName := "user-claim-1"
	userPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "user-pod-1", Namespace: "default",
			Annotations: map[string]string{claim.AnnotationAllocationID: "r1"},
		},
		Spec: corev1.PodSpec{
			ResourceClaims: []corev1.PodResourceClaim{{Name: "gpu", ResourceClaimName: &claimName}},
			Containers: []corev1.Container{{
				Name: "workload", Image: "dra-workload:e2e", Command: []string{"sleep", "300"},
			}},
		},
	}
	created, err := env.pods.Create(ctx, userPod, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	*env.now = 2000
	if _, err := env.ctrl.Reconcile(ctx, 2000, env.client); err != nil {
		t.Fatalf("start with user Pod: %v", err)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "active" || booking.PodUID != string(created.UID) {
		t.Fatalf("booking=%+v want adopted pod UID %s", booking, created.UID)
	}
	if len(env.pods.pods) != 1 {
		t.Fatalf("controller created a duplicate Pod: %+v", env.pods.pods)
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].PodUID != string(created.UID) {
		t.Fatalf("lease=%+v err=%v", leases, err)
	}
}

func TestClaimRuntimeRejectsMissingWorkloadImage(t *testing.T) {
	runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{DriverName: "d", DeviceClassName: "c"}, DefaultNamespace: "default"}
	_, err := runtime.AcquireHold(context.Background(), reservation.Booking{
		RequestID: "r1", StartMillis: 2000, EndMillis: 5000,
		Placement: model.Placement{Node: "node-a", CardID: "node-a/card-0"},
		PoolID:    "node-a", DeviceID: "gpu-0",
	}, 1500)
	if err == nil || err.Error() == "" {
		t.Fatal("missing image accepted")
	}
}
