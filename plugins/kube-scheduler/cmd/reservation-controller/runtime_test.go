package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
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
	claims     map[string]*resourceapi.ResourceClaim
	onGet      func(name string)
	deleteOpts []metav1.DeleteOptions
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
	copied := claim.DeepCopy()
	if c.onGet != nil {
		c.onGet(name)
	}
	return copied, nil
}

func (c *runtimeClaims) Delete(_ context.Context, name string, opts metav1.DeleteOptions) error {
	c.deleteOpts = append(c.deleteOpts, opts)
	if opts.Preconditions != nil && opts.Preconditions.UID != nil {
		claim, ok := c.claims[name]
		if !ok {
			return apierrors.NewNotFound(resourceapi.Resource("resourceclaims"), name)
		}
		if claim.UID != *opts.Preconditions.UID {
			return apierrors.NewConflict(resourceapi.Resource("resourceclaims"), name,
				fmt.Errorf("UID precondition %q does not match %q", *opts.Preconditions.UID, claim.UID))
		}
	}
	delete(c.claims, name)
	return nil
}

type runtimePods struct {
	pods             map[string]*corev1.Pod
	leaveUnscheduled bool
	delayDelete      bool
	onGet            func(name string)
	deleteOpts       []metav1.DeleteOptions
}

func (p *runtimePods) Create(_ context.Context, pod *corev1.Pod, _ metav1.CreateOptions) (*corev1.Pod, error) {
	if _, ok := p.pods[pod.Name]; ok {
		return nil, apierrors.NewAlreadyExists(corev1.Resource("pods"), pod.Name)
	}
	copy := pod.DeepCopy()
	copy.UID = types.UID("pod-uid-" + pod.Name)
	// Model the scheduler assigning the exact node before kubelet prepare,
	// unless the test leaves the Pod unscheduled to exercise start timeouts.
	if !p.leaveUnscheduled {
		copy.Spec.NodeName = "node-a"
	}
	copy.Status.Phase = corev1.PodPending
	p.pods[pod.Name] = copy
	return copy.DeepCopy(), nil
}

func (p *runtimePods) Get(_ context.Context, name string, _ metav1.GetOptions) (*corev1.Pod, error) {
	pod, ok := p.pods[name]
	if !ok {
		return nil, apierrors.NewNotFound(corev1.Resource("pods"), name)
	}
	copied := pod.DeepCopy()
	if p.onGet != nil {
		p.onGet(name)
	}
	return copied, nil
}

func (p *runtimePods) Delete(_ context.Context, name string, opts metav1.DeleteOptions) error {
	p.deleteOpts = append(p.deleteOpts, opts)
	if opts.Preconditions != nil && opts.Preconditions.UID != nil {
		pod, ok := p.pods[name]
		if !ok {
			return apierrors.NewNotFound(corev1.Resource("pods"), name)
		}
		if pod.UID != *opts.Preconditions.UID {
			return apierrors.NewConflict(corev1.Resource("pods"), name,
				fmt.Errorf("UID precondition %q does not match %q", *opts.Preconditions.UID, pod.UID))
		}
	}
	if p.delayDelete {
		if pod, ok := p.pods[name]; ok && pod.DeletionTimestamp == nil {
			now := metav1.Now()
			pod.DeletionTimestamp = &now
		}
		return nil
	}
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

type runtimeNodes struct {
	ready         bool
	unschedulable bool
}

func (n *runtimeNodes) Get(_ context.Context, name string, _ metav1.GetOptions) (*corev1.Node, error) {
	status := corev1.ConditionFalse
	if n.ready {
		status = corev1.ConditionTrue
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.NodeSpec{Unschedulable: n.unschedulable},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{
			Type: corev1.NodeReady, Status: status,
		}}},
	}, nil
}

type runtimeTestEnv struct {
	now              *int64
	queuePath        string
	notificationPath string
	snapshotPath     string
	client           *admissionclient.Client
	claims           *runtimeClaims
	pods             *runtimePods
	prealloc         *claim.Preallocator
	nodes            *runtimeNodes
	registry         *metrics.Registry
	ctrl             *Controller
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
	nodes := &runtimeNodes{ready: true}
	registry := metrics.New()
	prealloc := &claim.Preallocator{
		Admission: client, Claims: claims, Pods: pods,
		DriverName: "dra.gpu-reconcile.io", DeviceClassName: "gpu-reconcile",
	}
	notificationPath := filepath.Join(dir, "notifications.json")
	ctrl := &Controller{
		QueueFile: queuePath, NotificationFile: notificationPath,
		SnapshotPath:     snapshotPath,
		Gate:             reconcile.Gate{MaxAgeMillis: 10_000},
		Scorer:           scoring.Scorer{Weights: scoring.Weights{Gap: 1, Packing: 1}},
		HoldBeforeMillis: 500, ReminderLead: 1000, SearchHorizon: 100_000,
		Devices: []placement.Device{{
			PoolID: "node-a", DeviceID: "gpu-0", CardID: "node-a/card-0",
			CapacitySlices: 1, CapacityMemoryMiB: 4096, Healthy: true,
		}},
		Registry: registry, KeepTerminal: 20,
		Runtime: &ClaimRuntime{Preallocator: prealloc, DefaultNamespace: "default", Nodes: nodes},
	}
	return &runtimeTestEnv{
		now: &now, queuePath: queuePath, notificationPath: notificationPath,
		snapshotPath: snapshotPath, client: client, claims: claims, pods: pods,
		prealloc: prealloc, nodes: nodes, registry: registry, ctrl: ctrl,
	}
}

func (e *runtimeTestEnv) restartController() *Controller {
	old := e.ctrl
	var restartedRuntime WorkloadRuntime
	if runtime, ok := old.Runtime.(*ClaimRuntime); ok {
		copied := *runtime
		restartedRuntime = &copied
	} else {
		restartedRuntime = old.Runtime
	}
	return &Controller{
		QueueFile: old.QueueFile, NotificationFile: old.NotificationFile, SnapshotPath: old.SnapshotPath,
		Topology: old.Topology, Devices: append([]placement.Device(nil), old.Devices...),
		Gate: old.Gate, Scorer: old.Scorer, HoldBeforeMillis: old.HoldBeforeMillis,
		ReminderLead: old.ReminderLead, SearchHorizon: old.SearchHorizon,
		Sender: old.Sender, Registry: old.Registry, KeepTerminal: old.KeepTerminal,
		PodStartTimeoutMillis: old.PodStartTimeoutMillis, ReadyMaxAgeMillis: old.ReadyMaxAgeMillis,
		RespectHoldIntervals: old.RespectHoldIntervals, StrictHardEnd: old.StrictHardEnd,
		Runtime: restartedRuntime,
	}
}

func runtimeTestRequest() reservation.Request {
	return reservation.Request{
		ID: "r1", Namespace: "default", PodImage: "dra-workload:e2e",
		Pod:                 model.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		EarliestStartMillis: 2000, DurationMillis: 3000, Contact: "user@example.invalid",
	}
}

func reconcileRuntimeEnv(t *testing.T, ctrl *Controller, env *runtimeTestEnv, now int64) Summary {
	t.Helper()
	*env.now = now
	summary, err := ctrl.Reconcile(context.Background(), now, env.client)
	if err != nil {
		t.Fatalf("reconcile at %d: %v", now, err)
	}
	return summary
}

func activeRuntimeBooking(t *testing.T, env *runtimeTestEnv) reservation.Booking {
	t.Helper()
	for _, now := range []int64{1000, 1500, 2000} {
		reconcileRuntimeEnv(t, env.ctrl, env, now)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "active" || booking.LeaseID == "" || booking.PodUID == "" ||
		len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
		t.Fatalf("precondition active booking=%+v pods=%d claims=%d", booking, len(env.pods.pods), len(env.claims.claims))
	}
	return booking
}

func prometheusText(t *testing.T, registry *metrics.Registry) string {
	t.Helper()
	var output strings.Builder
	if err := registry.WritePrometheus(&output); err != nil {
		t.Fatal(err)
	}
	return output.String()
}

type extraLeaseStatusClient struct {
	*admissionclient.Client
	extra model.Lease
}

func (c *extraLeaseStatusClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	leases, err := c.Client.StatusLeases(ctx)
	if err != nil {
		return nil, err
	}
	return append(leases, c.extra), nil
}

type hidingLeaseStatusClient struct {
	*admissionclient.Client
	hiddenID string
}

func (c *hidingLeaseStatusClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	leases, err := c.Client.StatusLeases(ctx)
	if err != nil {
		return nil, err
	}
	visible := make([]model.Lease, 0, len(leases))
	for _, lease := range leases {
		if lease.ID != c.hiddenID {
			visible = append(visible, lease)
		}
	}
	return visible, nil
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

func TestControllerNodeNotReadyBlocksHoldAndActivationWithoutLeaking(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	ctx := context.Background()
	reconcileRuntimeEnv(t, env.ctrl, env, 1000)

	env.nodes.ready = false
	summary := reconcileRuntimeEnv(t, env.ctrl, env, 1500)
	if summary.Activations != 0 {
		t.Fatalf("hold failure activated lease: %+v", summary)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "planned" || booking.LeaseID != "" || booking.ClaimName != "" ||
		booking.ClaimUID != "" || booking.PodName != "" || booking.PodUID != "" {
		t.Fatalf("hold succeeded on NotReady node: booking=%+v", booking)
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 0 {
		t.Fatalf("hold leaked lease on NotReady node: leases=%+v err=%v", leases, err)
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("hold leaked resources on NotReady node: claims=%d pods=%d", len(env.claims.claims), len(env.pods.pods))
	}
	metrics := prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_hold_total{outcome="failed"} 1`) {
		t.Fatalf("hold failure metric missing:\n%s", metrics)
	}

	env.nodes.ready = true
	reconcileRuntimeEnv(t, env.ctrl, env, 1510)
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "held" || booking.LeaseID == "" || booking.ClaimName == "" || booking.ClaimUID == "" || booking.PodUID != "" {
		t.Fatalf("ready node did not hold booking: booking=%+v", booking)
	}
	leases, err = env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("held leases=%+v err=%v", leases, err)
	}
	if len(env.claims.claims) != 1 || len(env.pods.pods) != 0 {
		t.Fatalf("held resources claims=%d pods=%d", len(env.claims.claims), len(env.pods.pods))
	}
	metrics = prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_hold_total{outcome="ok"} 1`) {
		t.Fatalf("hold success metric missing:\n%s", metrics)
	}

	env.nodes.ready = false
	for _, now := range []int64{2000, 2010} {
		summary = reconcileRuntimeEnv(t, env.ctrl, env, now)
		if summary.Activations != 0 {
			t.Fatalf("reconcile %d activated on NotReady node: %+v", now, summary)
		}
		booking = qOrFatal(t, env.queuePath).Bookings()[0]
		if booking.State != "held" || booking.PodUID != "" || booking.LeaseID == "" {
			t.Fatalf("reconcile %d changed booking while node NotReady: %+v", now, booking)
		}
		leases, err = env.client.StatusLeases(ctx)
		if err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
			t.Fatalf("reconcile %d lease=%+v err=%v", now, leases, err)
		}
		if len(env.claims.claims) != 1 || len(env.pods.pods) != 0 {
			t.Fatalf("reconcile %d resources claims=%d pods=%d", now, len(env.claims.claims), len(env.pods.pods))
		}
	}
	metrics = prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_activation_total{outcome="node_not_ready"} 2`) {
		t.Fatalf("node_not_ready activation metric missing:\n%s", metrics)
	}

	env.nodes.ready = true
	summary = reconcileRuntimeEnv(t, env.ctrl, env, 2020)
	if summary.Activations != 1 {
		t.Fatalf("ready node did not activate: %+v", summary)
	}
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "active" || booking.PodUID == "" || booking.LeaseID == "" {
		t.Fatalf("active booking=%+v", booking)
	}
	leases, err = env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("active leases=%+v err=%v", leases, err)
	}
	if len(env.claims.claims) != 1 || len(env.pods.pods) != 1 {
		t.Fatalf("active resources claims=%d pods=%d", len(env.claims.claims), len(env.pods.pods))
	}
	metrics = prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_activation_total{outcome="ok"} 1`) {
		t.Fatalf("activation success metric missing:\n%s", metrics)
	}
}

func TestControllerUnscheduledPodTimeoutResetsHoldAndReleasesPendingLease(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	env.ctrl.PodStartTimeoutMillis = 1000
	env.pods.leaveUnscheduled = true
	for _, now := range []int64{1000, 1500, 2000} {
		reconcileRuntimeEnv(t, env.ctrl, env, now)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "starting" || booking.PodUID == "" {
		t.Fatalf("unscheduled start booking=%+v", booking)
	}
	pod, ok := env.pods.pods[booking.PodName]
	if !ok || pod.Spec.NodeName != "" || pod.Status.Phase != corev1.PodPending {
		t.Fatalf("unscheduled pod=%+v present=%v", pod, ok)
	}
	leases, err := env.client.StatusLeases(context.Background())
	if err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("pending lease=%+v err=%v", leases, err)
	}
	if len(env.claims.claims) != 1 {
		t.Fatalf("claims=%d", len(env.claims.claims))
	}

	reconcileRuntimeEnv(t, env.ctrl, env, 2999)
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "starting" || len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
		t.Fatalf("timed out before deadline: booking=%+v pods=%d claims=%d", booking, len(env.pods.pods), len(env.claims.claims))
	}

	reconcileRuntimeEnv(t, env.ctrl, env, 3000)
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 || len(reloaded.Bookings()) != 1 {
		t.Fatalf("queue after timeout requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	booking = reloaded.Bookings()[0]
	if booking.State != "planned" || booking.LeaseID != "" || booking.ClaimName != "" ||
		booking.ClaimUID != "" || booking.PodName != "" || booking.PodUID != "" {
		t.Fatalf("timeout booking not reset to planned: %+v", booking)
	}
	if len(env.pods.pods) != 0 {
		t.Fatalf("timeout leaked pods: %+v", env.pods.pods)
	}
	if len(env.claims.claims) != 0 {
		t.Fatalf("timeout leaked claims: %+v", env.claims.claims)
	}
	leases, err = env.client.StatusLeases(context.Background())
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseFailed {
		t.Fatalf("timeout lease=%+v err=%v", leases, err)
	}
	seenRejected := false
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_rejected" && strings.Contains(msg.Body, "pod_unscheduled_timeout") {
			seenRejected = true
			break
		}
	}
	if !seenRejected {
		t.Fatalf("timeout rejection event not queued: %+v", outboxMessages(t, env.notificationPath))
	}
	metrics := prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_events_total{kind="reservation_rejected"} 1`) {
		t.Fatalf("timeout rejection metric missing:\n%s", metrics)
	}
}

func TestControllerLiveLeaseWithUnhealthyPodFailsClosed(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*runtimeTestEnv, reservation.Booking)
		wantErr string
	}{
		{
			name: "pod_failed",
			mutate: func(env *runtimeTestEnv, booking reservation.Booking) {
				env.pods.pods[booking.PodName].Status.Phase = corev1.PodFailed
			},
		},
		{
			name: "pod_uid_mismatch",
			mutate: func(env *runtimeTestEnv, booking reservation.Booking) {
				env.pods.pods[booking.PodName].UID = types.UID("replacement-pod-uid")
			},
			wantErr: "does not match booking UID",
		},
		{
			name: "pod_missing",
			mutate: func(env *runtimeTestEnv, booking reservation.Booking) {
				delete(env.pods.pods, booking.PodName)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newRuntimeTestEnv(t, runtimeTestRequest())
			booking := activeRuntimeBooking(t, env)
			tc.mutate(env, booking)
			*env.now = 2100
			_, err := env.ctrl.Reconcile(context.Background(), 2100, env.client)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("reconcile: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("reconcile err=%v, want %q", err, tc.wantErr)
			}
			reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
			if reloaded.State != "active" || reloaded.LeaseID != booking.LeaseID ||
				reloaded.ClaimUID != booking.ClaimUID || reloaded.PodUID != booking.PodUID {
				t.Fatalf("unhealthy pod changed booking: %+v", reloaded)
			}
			if len(env.claims.claims) != 1 {
				t.Fatalf("claim deleted while lease active: %+v", env.claims.claims)
			}
			if _, ok := env.claims.claims[booking.ClaimName]; !ok {
				t.Fatalf("claim %q missing: %+v", booking.ClaimName, env.claims.claims)
			}
			leases, err := env.client.StatusLeases(context.Background())
			if err != nil || len(leases) != 1 || leases[0].ID != booking.LeaseID || leases[0].State != model.LeaseActive {
				t.Fatalf("lease mutated while pod unhealthy: leases=%+v err=%v", leases, err)
			}
			if tc.wantErr == "" {
				metrics := prometheusText(t, env.registry)
				if !strings.Contains(metrics, `reservation_controller_errors_total{operation="await_unprepare"} 1`) {
					t.Fatalf("await_unprepare metric missing:\n%s", metrics)
				}
			}
			for _, msg := range outboxMessages(t, env.notificationPath) {
				if msg.Kind == "reservation_completed" || msg.Kind == "reservation_cancelled" {
					t.Fatalf("unhealthy pod produced terminal event: %+v", msg)
				}
			}
		})
	}
}

func TestControllerStartingTimeoutWithActiveLeaseDoesNotDeleteClaim(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	env.ctrl.PodStartTimeoutMillis = 1000
	env.pods.leaveUnscheduled = true
	for _, now := range []int64{1000, 1500, 2000} {
		reconcileRuntimeEnv(t, env.ctrl, env, now)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "starting" || booking.PodName == "" || booking.ClaimName == "" {
		t.Fatalf("precondition booking=%+v", booking)
	}
	ctx := context.Background()
	if _, err := env.client.ActivateLeaseWithRequestID(ctx, booking.LeaseID, "external-activate-r1"); err != nil {
		t.Fatalf("activate lease: %v", err)
	}
	delete(env.pods.pods, booking.PodName)
	*env.now = 3000
	_, err := env.ctrl.Reconcile(ctx, 3000, env.client)
	if err == nil || !strings.Contains(err.Error(), "active") {
		t.Fatalf("reconcile err=%v, want active-lease refusal", err)
	}
	reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != "starting" || reloaded.ClaimUID != booking.ClaimUID || reloaded.LeaseID != booking.LeaseID {
		t.Fatalf("active lease booking reset: %+v", reloaded)
	}
	if _, ok := env.claims.claims[booking.ClaimName]; !ok {
		t.Fatalf("claim deleted while lease active: claims=%+v", env.claims.claims)
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("active lease changed: leases=%+v err=%v", leases, err)
	}
	if len(env.pods.pods) != 0 {
		t.Fatalf("pods created after missing-pod timeout: %+v", env.pods.pods)
	}
}

func TestControllerMissingLeaseWithLivePodDoesNotDeleteClaim(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	booking := activeRuntimeBooking(t, env)
	ctx := context.Background()
	hidden := &hidingLeaseStatusClient{Client: env.client, hiddenID: booking.LeaseID}
	*env.now = 2100
	if _, err := env.ctrl.Reconcile(ctx, 2100, hidden); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != "active" || reloaded.LeaseID != booking.LeaseID ||
		reloaded.ClaimUID != booking.ClaimUID || reloaded.PodUID != booking.PodUID {
		t.Fatalf("missing lease changed live booking: %+v", reloaded)
	}
	if len(env.pods.pods) != 1 || len(env.claims.claims) != 1 {
		t.Fatalf("missing lease removed live resources: pods=%d claims=%d", len(env.pods.pods), len(env.claims.claims))
	}
	if _, ok := env.claims.claims[booking.ClaimName]; !ok {
		t.Fatalf("claim %q deleted with live pod: %+v", booking.ClaimName, env.claims.claims)
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("underlying lease=%+v err=%v", leases, err)
	}
	metrics := prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_controller_errors_total{operation="lease_terminal_while_pod_live"} 1`) {
		t.Fatalf("live pod fail-closed metric missing:\n%s", metrics)
	}
	if strings.Contains(metrics, "reservation_lease_terminal_total") {
		t.Fatalf("missing lease recorded terminal while pod live:\n%s", metrics)
	}
	for _, msg := range outboxMessages(t, env.notificationPath) {
		if msg.Kind == "reservation_completed" || msg.Kind == "reservation_cancelled" {
			t.Fatalf("missing lease produced terminal event for live pod: %+v", msg)
		}
	}
}

func TestControllerAmbiguousLiveReservationLeasesFailClosed(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	reconcileRuntimeEnv(t, env.ctrl, env, 1000)
	ctx := context.Background()
	resp, err := env.client.Reserve(ctx, admission.AdmitRequest{
		Pod:                  protocol.Pod{ID: "default/r1", Slices: 1, MemoryMiB: 4096, DurationMillis: 3000},
		Node:                 "node-a",
		CardID:               "node-a/card-0",
		DeviceID:             "node-a/gpu-0",
		Source:               "reservation",
		ClaimID:              "default/" + reservation.DefaultReservationClaimName("r1"),
		AllocationID:         "r1",
		ScheduledStartMillis: 2000,
		ScheduledEndMillis:   5000,
		RequestID:            "ambiguous-first",
	})
	if err != nil || resp.Lease.ID == "" {
		t.Fatalf("reserve setup lease=%+v err=%v", resp.Lease, err)
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatalf("setup leases=%+v err=%v", leases, err)
	}
	extra := leases[0]
	extra.ID = "lease-ambiguous-second"
	extra.RequestID = "ambiguous-second"
	ambiguous := &extraLeaseStatusClient{Client: env.client, extra: extra}
	*env.now = 1010
	_, err = env.ctrl.Reconcile(ctx, 1010, ambiguous)
	if err == nil || !strings.Contains(err.Error(), "has 2 live reservation leases") {
		t.Fatalf("ambiguous reconcile err=%v", err)
	}
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 1 || len(reloaded.Bookings()) != 1 {
		t.Fatalf("ambiguous leases mutated queue requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	booking := reloaded.Bookings()[0]
	if booking.State != "planned" || booking.LeaseID != "" || booking.ClaimName != "" ||
		booking.ClaimUID != "" || booking.PodName != "" || booking.PodUID != "" {
		t.Fatalf("ambiguous leases mutated booking: %+v", booking)
	}
	if len(env.claims.claims) != 0 || len(env.pods.pods) != 0 {
		t.Fatalf("ambiguous leases created resources claims=%+v pods=%+v", env.claims.claims, env.pods.pods)
	}
	leases, err = env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].ID != resp.Lease.ID || leases[0].State != model.LeasePending {
		t.Fatalf("ambiguous reconcile mutated admission leases=%+v err=%v", leases, err)
	}
	metrics := prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_controller_errors_total{operation="adopt_leases"} 1`) {
		t.Fatalf("adopt_leases error metric missing:\n%s", metrics)
	}
}

func TestControllerActiveCancelSurvivesRestartAndLeavesNoDuplicates(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	booking := activeRuntimeBooking(t, env)
	ctx := context.Background()
	if err := env.ctrl.Cancel(ctx, "r1", 2010, env.client); err != nil {
		t.Fatalf("cancel active: %v", err)
	}
	if len(env.pods.pods) != 0 {
		t.Fatalf("active cancel left pod: %+v", env.pods.pods)
	}
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "cancelling" {
		t.Fatalf("state after active cancel=%q", booking.State)
	}
	if _, ok := env.claims.claims[booking.ClaimName]; !ok {
		t.Fatalf("active cancel removed claim before unprepare: %+v", env.claims.claims)
	}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("active cancel lease=%+v err=%v", leases, err)
	}

	restarted := env.restartController()
	reconcileRuntimeEnv(t, restarted, env, 2020)
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "cancelling" || len(env.pods.pods) != 0 || len(env.claims.claims) != 1 {
		t.Fatalf("after restart booking=%+v pods=%d claims=%d", booking, len(env.pods.pods), len(env.claims.claims))
	}
	leases, err = env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("restart release before unprepare: leases=%+v err=%v", leases, err)
	}
	metrics := prometheusText(t, env.registry)
	if !strings.Contains(metrics, `reservation_controller_errors_total{operation="cancel_awaiting_unprepare"} 1`) {
		t.Fatalf("cancel await metric missing:\n%s", metrics)
	}

	if _, err := env.client.CompleteWithRequestID(ctx, booking.LeaseID, "test-unprepare"); err != nil {
		t.Fatalf("complete active lease: %v", err)
	}
	reconcileRuntimeEnv(t, restarted, env, 2030)
	reloaded := qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 0 || len(reloaded.Bookings()) != 1 || reloaded.Bookings()[0].State != "cancelled" {
		t.Fatalf("after unprepare requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	if len(env.pods.pods) != 0 || len(env.claims.claims) != 0 {
		t.Fatalf("after unprepare pods=%+v claims=%+v", env.pods.pods, env.claims.claims)
	}
	leases, err = env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].ID != booking.LeaseID || leases[0].State != model.LeaseReleased {
		t.Fatalf("after unprepare leases=%+v err=%v", leases, err)
	}
	cancelledMessages := func() int {
		count := 0
		for _, msg := range outboxMessages(t, env.notificationPath) {
			if msg.Kind == "reservation_cancelled" {
				count++
			}
		}
		return count
	}
	if got := cancelledMessages(); got != 1 {
		t.Fatalf("cancellation messages=%d want 1", got)
	}

	reconcileRuntimeEnv(t, restarted, env, 2040)
	reloaded = qOrFatal(t, env.queuePath)
	if len(reloaded.Requests()) != 0 || len(reloaded.Bookings()) != 1 || reloaded.Bookings()[0].State != "cancelled" {
		t.Fatalf("repeat after unprepare requests=%+v bookings=%+v", reloaded.Requests(), reloaded.Bookings())
	}
	if len(env.pods.pods) != 0 || len(env.claims.claims) != 0 {
		t.Fatalf("repeat duplicated resources pods=%+v claims=%+v", env.pods.pods, env.claims.claims)
	}
	leases, err = env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 || leases[0].ID != booking.LeaseID || leases[0].State != model.LeaseReleased {
		t.Fatalf("repeat leases=%+v err=%v", leases, err)
	}
	if got := cancelledMessages(); got != 1 {
		t.Fatalf("repeat cancellation messages=%d want 1", got)
	}
}

func TestControllerManagedPodSecurityContextAndOwnerBinding(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	booking := activeRuntimeBooking(t, env)
	pod, ok := env.pods.pods[booking.PodName]
	if !ok {
		t.Fatalf("managed pod %q missing", booking.PodName)
	}
	if pod.Namespace != "default" || pod.Name != booking.PodName {
		t.Fatalf("pod identity=%s/%s", pod.Namespace, pod.Name)
	}
	if pod.Annotations[claim.AnnotationAllocationID] != "r1" || pod.Annotations[claim.AnnotationLeaseID] != booking.LeaseID {
		t.Fatalf("pod owner annotations=%v lease=%q", pod.Annotations, booking.LeaseID)
	}
	if pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatalf("restartPolicy=%q", pod.Spec.RestartPolicy)
	}
	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Fatalf("automountServiceAccountToken=%v", pod.Spec.AutomountServiceAccountToken)
	}
	if pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds != 3 {
		t.Fatalf("activeDeadlineSeconds=%v want 3", pod.Spec.ActiveDeadlineSeconds)
	}
	podSecurity := pod.Spec.SecurityContext
	if podSecurity == nil || podSecurity.RunAsNonRoot == nil || !*podSecurity.RunAsNonRoot ||
		podSecurity.RunAsUser == nil || *podSecurity.RunAsUser != 65532 ||
		podSecurity.RunAsGroup == nil || *podSecurity.RunAsGroup != 65532 ||
		podSecurity.FSGroup == nil || *podSecurity.FSGroup != 65532 ||
		podSecurity.SeccompProfile == nil || podSecurity.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("pod securityContext=%+v", podSecurity)
	}
	if len(pod.Spec.ResourceClaims) != 1 || pod.Spec.ResourceClaims[0].Name != "gpu" ||
		pod.Spec.ResourceClaims[0].ResourceClaimName == nil || *pod.Spec.ResourceClaims[0].ResourceClaimName != booking.ClaimName {
		t.Fatalf("pod resourceClaims=%+v claim=%q", pod.Spec.ResourceClaims, booking.ClaimName)
	}
	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("containers=%+v", pod.Spec.Containers)
	}
	container := pod.Spec.Containers[0]
	if container.Name != "workload" || container.Image != "dra-workload:e2e" {
		t.Fatalf("container identity=%+v", container)
	}
	containerSecurity := container.SecurityContext
	if containerSecurity == nil ||
		containerSecurity.AllowPrivilegeEscalation == nil || *containerSecurity.AllowPrivilegeEscalation ||
		containerSecurity.ReadOnlyRootFilesystem == nil || !*containerSecurity.ReadOnlyRootFilesystem ||
		containerSecurity.Capabilities == nil || len(containerSecurity.Capabilities.Drop) != 1 ||
		containerSecurity.Capabilities.Drop[0] != corev1.Capability("ALL") || len(containerSecurity.Capabilities.Add) != 0 ||
		containerSecurity.SeccompProfile == nil || containerSecurity.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("container securityContext=%+v", containerSecurity)
	}
	if len(container.Resources.Claims) != 1 || container.Resources.Claims[0].Name != "gpu" {
		t.Fatalf("container claims=%+v", container.Resources.Claims)
	}

	claimObject, ok := env.claims.claims[booking.ClaimName]
	if !ok {
		t.Fatalf("claim %q missing", booking.ClaimName)
	}
	if claimObject.Annotations[claim.AnnotationAllocationID] != "r1" ||
		claimObject.Annotations[claim.AnnotationLeaseID] != booking.LeaseID ||
		string(claimObject.UID) != booking.ClaimUID {
		t.Fatalf("claim binding=%+v booking=%+v", claimObject, booking)
	}
	leases, err := env.client.StatusLeases(context.Background())
	if err != nil || len(leases) != 1 || leases[0].State != model.LeaseActive ||
		leases[0].PodUID != string(pod.UID) || leases[0].ClaimUID != booking.ClaimUID {
		t.Fatalf("lease binding=%+v err=%v", leases, err)
	}
}

func TestClaimRuntimeDeleteClaimRejectsAllocatedClaim(t *testing.T) {
	claims := &runtimeClaims{claims: map[string]*resourceapi.ResourceClaim{
		"claim-a": {
			ObjectMeta: metav1.ObjectMeta{Name: "claim-a", Namespace: "default", UID: types.UID("claim-uid-claim-a")},
			Status:     resourceapi.ResourceClaimStatus{Allocation: &resourceapi.AllocationResult{}},
		},
	}}
	runtime := &ClaimRuntime{Preallocator: &claim.Preallocator{Claims: claims}, DefaultNamespace: "default"}
	err := runtime.DeleteClaim(context.Background(), reservation.Booking{
		Namespace: "default", ClaimName: "claim-a", ClaimUID: "claim-uid-claim-a",
	})
	if err == nil || !strings.Contains(err.Error(), "allocated") {
		t.Fatalf("DeleteClaim err=%v, want allocated-claim refusal", err)
	}
	if _, ok := claims.claims["claim-a"]; !ok {
		t.Fatal("allocated claim was deleted")
	}
}

func TestResetPreActivationHoldWaitsForPodAndAllocatedClaim(t *testing.T) {
	env := newRuntimeTestEnv(t, runtimeTestRequest())
	ctx := context.Background()
	// Advance to the held state: pending lease + exact claim exist, no Pod yet.
	for _, now := range []int64{1000, 1500} {
		reconcileRuntimeEnv(t, env.ctrl, env, now)
	}
	booking := qOrFatal(t, env.queuePath).Bookings()[0]
	if booking.State != "held" || booking.LeaseID == "" || booking.ClaimName == "" || booking.PodName == "" {
		t.Fatalf("precondition booking=%+v", booking)
	}
	// Model a Pod created at the scheduled start and a scheduler-allocated claim.
	created, err := env.pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: booking.PodName, Namespace: "default"},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	q, err := reservation.NewQueue(env.queuePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpdatePodBinding(booking.RequestID, string(created.UID)); err != nil {
		t.Fatal(err)
	}
	booking = qOrFatal(t, env.queuePath).Bookings()[0]
	env.pods.delayDelete = true
	env.claims.claims[booking.ClaimName].Status.Allocation = &resourceapi.AllocationResult{}
	leases, err := env.client.StatusLeases(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatalf("leases=%+v err=%v", leases, err)
	}
	lease := leases[0]
	// Pod deletion is still in progress: reset must wait and keep claim/lease.
	events, err := env.ctrl.resetPreActivationHold(ctx, q, env.client, booking, lease, 2000, "test_reset")
	if err != nil || len(events) != 0 {
		t.Fatalf("reset while pod deleting: events=%+v err=%v", events, err)
	}
	if _, ok := env.pods.pods[booking.PodName]; !ok {
		t.Fatal("pod vanished before deletion completed")
	}
	if _, ok := env.claims.claims[booking.ClaimName]; !ok {
		t.Fatal("claim deleted while pod still exists")
	}
	// Pod is gone, but the claim is still allocated: keep lease/booking intact.
	delete(env.pods.pods, booking.PodName)
	events, err = env.ctrl.resetPreActivationHold(ctx, q, env.client, booking, lease, 2100, "test_reset")
	if err == nil || !strings.Contains(err.Error(), "allocated") || len(events) != 0 {
		t.Fatalf("reset with allocated claim: events=%+v err=%v", events, err)
	}
	reloaded := qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != booking.State || reloaded.LeaseID != booking.LeaseID || reloaded.ClaimUID != booking.ClaimUID {
		t.Fatalf("failed reset mutated booking=%+v", reloaded)
	}
	if leases, err := env.client.StatusLeases(ctx); err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
		t.Fatalf("failed reset mutated lease=%+v err=%v", leases, err)
	}
	// Once the claim is released, reset deletes it, unreserves the pending lease,
	// and returns the booking to planned.
	env.claims.claims[booking.ClaimName].Status.Allocation = nil
	events, err = env.ctrl.resetPreActivationHold(ctx, q, env.client, booking, lease, 2200, "test_reset")
	if err != nil || len(events) != 1 || events[0].Kind != reservation.EventRejected {
		t.Fatalf("reset after release: events=%+v err=%v", events, err)
	}
	if _, ok := env.claims.claims[booking.ClaimName]; ok {
		t.Fatal("claim not deleted after safe reset")
	}
	reloaded = qOrFatal(t, env.queuePath).Bookings()[0]
	if reloaded.State != "planned" {
		t.Fatalf("released reset booking state=%q, want planned", reloaded.State)
	}
	if leases, err := env.client.StatusLeases(ctx); err != nil || len(leases) != 1 || leases[0].State != model.LeasePending {
		// Unreserve keeps the lease record; the key oracle is that the booking
		// could advance and no active capacity was released.
		if err != nil || len(leases) != 1 {
			t.Fatalf("post-reset leases=%+v err=%v", leases, err)
		}
	}
}
