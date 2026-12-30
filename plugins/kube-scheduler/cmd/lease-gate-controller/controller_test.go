package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/extender"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

type mutableCardSource struct {
	mu    sync.Mutex
	cards []model.Card
}

func (s *mutableCardSource) Cards(int64) ([]model.Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Card(nil), s.cards...), nil
}

func (s *mutableCardSource) set(cards []model.Card) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = append([]model.Card(nil), cards...)
}

func gateTestCard() model.Card {
	return model.Card{
		ID: "card-a", Node: "node-a", Form: model.FormTimeSlice,
		SliceCount: 4, UsedSlices: 0, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
}

type authorizationRecorder struct {
	mu      sync.Mutex
	headers []string
}

func (r *authorizationRecorder) record(header string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.headers = append(r.headers, header)
}

func (r *authorizationRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.headers...)
}

type admissionFixture struct {
	server *httptest.Server
	store  *lease.Store
	source *mutableCardSource
	record *authorizationRecorder
	client *admissionclient.Client
	clock  *int64
}

func newAdmissionFixture(t *testing.T) *admissionFixture {
	return newAdmissionFixtureWithConfig(t, nil)
}

func newAdmissionFixtureWithConfig(t *testing.T, configure func(*admission.Config)) *admissionFixture {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{gateTestCard()}}
	clock := new(int64)
	*clock = 1500
	config := admission.Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: source,
		Callers: []admission.Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return *clock },
	}
	if configure != nil {
		configure(&config)
	}
	handler, err := admission.NewActiveHandler(config)
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	recorder := &authorizationRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.record(r.Header.Get("Authorization"))
		handler.Mux().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client, err := admissionclient.New(server.URL, "owner-token")
	if err != nil {
		t.Fatal(err)
	}
	return &admissionFixture{
		server: server,
		store:  store,
		source: source,
		record: recorder,
		client: client,
		clock:  clock,
	}
}

func gatedGPUPod(name, uid string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       "default",
			UID:             types.UID(uid),
			ResourceVersion: "1",
			Annotations: map[string]string{
				extender.AnnotationMemoryMiB: "1024",
			},
		},
		Spec: corev1.PodSpec{
			SchedulingGates: []corev1.PodSchedulingGate{{Name: schedulingGateName}},
			Containers: []corev1.Container{{
				Name: "workload",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{resourceGPU: resource.MustParse("1")},
				},
			}},
		},
	}
}

type testClock struct {
	mu      sync.Mutex
	current time.Time
}

func newTestClock() *testClock {
	return &testClock{current: time.Unix(1000, 0)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

func (c *testClock) Advance(duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = c.current.Add(duration)
}

func newFakeController(t *testing.T, kube kubernetes.Interface, leaseAPI admissionClient, node, card string, clock *testClock) *Controller {
	t.Helper()
	controller := newController(kube, directPodSource{client: kube, namespace: "default"}, leaseAPI, node, card, 100*time.Millisecond, 400*time.Millisecond)
	controller.namespace = "default"
	if clock != nil {
		controller.now = clock.Now
	}
	return controller
}

func fixtureLeases(fixture *admissionFixture) []model.Lease {
	return fixture.store.Manager().List()
}

func TestReconcileReservesBindsActivatesAnnotatesAndRemovesGate(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-1")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate was not removed")
	}
	leaseID := updated.Annotations[annotationLeaseID]
	if leaseID == "" {
		t.Fatal("pod has no lease ID annotation")
	}
	if got := updated.Annotations[annotationLeaseCardID]; got != "card-a" {
		t.Fatalf("lease card annotation = %q, want card-a", got)
	}
	if got := updated.Annotations[annotationLeaseNode]; got != "node-a" {
		t.Fatalf("lease node annotation = %q, want node-a", got)
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 {
		t.Fatalf("leases = %+v, want one lease", leases)
	}
	created := leases[0]
	if created.ID != leaseID || created.State != model.LeaseActive || created.PodUID != "uid-1" ||
		created.PodID != "default/gpu-pod" || created.Placement.Node != "node-a" || created.Placement.CardID != "card-a" {
		t.Fatalf("created lease = %+v, want active bound lease matching pod annotations", created)
	}
	headers := fixture.record.snapshot()
	if len(headers) < 3 {
		t.Fatalf("admission requests = %v, want reserve, bind, and activate", headers)
	}
	for _, header := range headers {
		if header != "Bearer owner-token" {
			t.Fatalf("admission Authorization header = %q, want owner token", header)
		}
	}
}

func TestRepeatedReconcileDoesNotCreateSecondLease(t *testing.T) {
	t.Run("annotated pod", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-2")
		kube := k8sfake.NewSimpleClientset(pod)
		clock := newTestClock()
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", clock)
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("first ReconcileOnce: %v", err)
		}
		revision := fixture.store.Revision()
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		updated.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
		if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("second ReconcileOnce: %v", err)
		}
		updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if hasSchedulingGate(updated) {
			t.Fatal("scheduling gate remained on annotated pod")
		}
		if leases := fixtureLeases(fixture); len(leases) != 1 {
			t.Fatalf("leases after repeat = %+v, want one", leases)
		}
		if got := fixture.store.Revision(); got != revision {
			t.Fatalf("admission revision changed from %d to %d without a lease mutation", revision, got)
		}
	})

	t.Run("annotations cleared", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-3")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("first ReconcileOnce: %v", err)
		}
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		delete(updated.Annotations, annotationLeaseID)
		delete(updated.Annotations, annotationLeaseCardID)
		delete(updated.Annotations, annotationLeaseNode)
		updated.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
		if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("second ReconcileOnce: %v", err)
		}
		updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if hasSchedulingGate(updated) {
			t.Fatal("scheduling gate remained after replay")
		}
		if updated.Annotations[annotationLeaseID] == "" {
			t.Fatal("lease annotations were not restored")
		}
		leases := fixtureLeases(fixture)
		if len(leases) != 1 || leases[0].State != model.LeaseActive || leases[0].PodUID != "uid-3" {
			t.Fatalf("leases after replay = %+v, want one active bound lease", leases)
		}
	})
}

func TestAnnotatedPodFailsClosedWhenLeaseIsMissing(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-4")
	pod.Annotations[annotationLeaseID] = "lease-missing"
	pod.Annotations[annotationLeaseCardID] = "card-a"
	pod.Annotations[annotationLeaseNode] = "node-a"
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "lease-missing") {
		t.Fatalf("ReconcileOnce error = %v, want missing annotated lease", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("scheduling gate was removed for a missing lease")
	}
	if leases := fixtureLeases(fixture); len(leases) != 0 {
		t.Fatalf("leases = %+v, want none", leases)
	}
}

func TestAnnotatedPendingPodIsBoundAndActivated(t *testing.T) {
	fixture := newAdmissionFixture(t)
	reserved, err := fixture.client.Reserve(context.Background(), admission.AdmitRequest{
		Pod:       protocol.Pod{ID: "default/gpu-pod", Slices: 1, MemoryMiB: 1024},
		Node:      "node-a",
		CardID:    "card-a",
		RequestID: "manual-reserve",
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserved lease state = %q, want pending", reserved.Lease.State)
	}
	pod := gatedGPUPod("gpu-pod", "uid-pending")
	pod.Annotations[annotationLeaseID] = reserved.Lease.ID
	pod.Annotations[annotationLeaseCardID] = "card-a"
	pod.Annotations[annotationLeaseNode] = "node-a"
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate remained on annotated pending pod")
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].ID != reserved.Lease.ID || leases[0].State != model.LeaseActive || leases[0].PodUID != "uid-pending" {
		t.Fatalf("leases = %+v, want the annotated lease active and bound", leases)
	}
}

func TestAnnotatedPodRejectsMismatchedCard(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-5")
	pod.Annotations[annotationLeaseID] = "lease-any"
	pod.Annotations[annotationLeaseCardID] = "card-b"
	pod.Annotations[annotationLeaseNode] = "node-a"
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "configured card") {
		t.Fatalf("ReconcileOnce error = %v, want configured card mismatch", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("scheduling gate was removed for a mismatched card annotation")
	}
}

func TestAdmissionUnreachableKeepsGate(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	client, err := admissionclient.New(url, "owner-token")
	if err != nil {
		t.Fatal(err)
	}
	pod := gatedGPUPod("gpu-pod", "uid-6")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("ReconcileOnce succeeded against an unreachable admission service")
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatalf("pod after unreachable admission = gates=%+v annotations=%v, want gate retained and no lease annotation", updated.Spec.SchedulingGates, updated.Annotations)
	}
}

func TestAdmissionRejectionsKeepGate(t *testing.T) {
	t.Run("stale card reserve conflict", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		stale := gateTestCard()
		stale.MeasuredAtMillis = 100
		fixture.source.set([]model.Card{stale})
		pod := gatedGPUPod("gpu-pod", "uid-7")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
		err := controller.ReconcileOnce(context.Background())
		if err == nil || !strings.Contains(err.Error(), "409") {
			t.Fatalf("ReconcileOnce error = %v, want 409 rejection", err)
		}
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
			t.Fatal("stale reserve rejection removed gate or annotated pod")
		}
		if leases := fixtureLeases(fixture); len(leases) != 0 {
			t.Fatalf("leases = %+v, want none after rejected reserve", leases)
		}
	})

	for _, status := range []int{http.StatusConflict, http.StatusUnprocessableEntity} {
		t.Run("rejection status", func(t *testing.T) {
			rejecting := rejectingAdmissionClient{status: status}
			pod := gatedGPUPod("gpu-pod", "uid-8")
			kube := k8sfake.NewSimpleClientset(pod)
			controller := newFakeController(t, kube, rejecting, "node-a", "card-a", newTestClock())
			if err := controller.ReconcileOnce(context.Background()); err == nil {
				t.Fatalf("ReconcileOnce succeeded for HTTP %d rejection", status)
			}
			updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
				t.Fatal("admission rejection removed gate or annotated pod")
			}
		})
	}
}

type rejectingAdmissionClient struct {
	status int
}

func (c rejectingAdmissionClient) Reserve(context.Context, admission.AdmitRequest) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, &admissionclient.APIError{StatusCode: c.status, Message: "injected rejection"}
}

func (c rejectingAdmissionClient) BindWithRequestID(context.Context, admission.BindRequest) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected bind")
}

func (c rejectingAdmissionClient) ActivateWithRequestID(context.Context, string, string) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected activate")
}

func (c rejectingAdmissionClient) StatusLeases(context.Context) ([]model.Lease, error) {
	return nil, nil
}

type hookAdmissionClient struct {
	inner             admissionClient
	mu                sync.Mutex
	bindCalls         int
	activateCalls     int
	failBindCount     int
	failActivateCount int
	beforeActivate    func()
}

func (c *hookAdmissionClient) Reserve(ctx context.Context, request admission.AdmitRequest) (admission.LeaseResponse, error) {
	return c.inner.Reserve(ctx, request)
}

func (c *hookAdmissionClient) BindWithRequestID(ctx context.Context, request admission.BindRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.bindCalls++
	fail := c.failBindCount > 0
	if fail {
		c.failBindCount--
	}
	c.mu.Unlock()
	if fail {
		return admission.LeaseResponse{}, errors.New("injected bind failure")
	}
	return c.inner.BindWithRequestID(ctx, request)
}

func (c *hookAdmissionClient) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.activateCalls++
	fail := c.failActivateCount > 0
	if fail {
		c.failActivateCount--
	}
	hook := c.beforeActivate
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	if fail {
		return admission.LeaseResponse{}, errors.New("injected activate failure")
	}
	return c.inner.ActivateWithRequestID(ctx, leaseID, requestID)
}

func (c *hookAdmissionClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	return c.inner.StatusLeases(ctx)
}

func TestBindFailureKeepsGateAndRetriesSameLease(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-9")
	kube := k8sfake.NewSimpleClientset(pod)
	clock := newTestClock()
	wrapped := &hookAdmissionClient{inner: fixture.client, failBindCount: 1}
	controller := newFakeController(t, kube, wrapped, "node-a", "card-a", clock)
	if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "injected bind failure") {
		t.Fatalf("first ReconcileOnce error = %v, want bind failure", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("bind failure removed gate or annotated pod")
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].PodUID != "" {
		t.Fatalf("leases after bind failure = %+v, want one pending unbound lease", leases)
	}
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce during backoff: %v", err)
	}
	if wrapped.bindCalls != 1 {
		t.Fatalf("bind calls during backoff = %d, want 1", wrapped.bindCalls)
	}
	clock.Advance(150 * time.Millisecond)
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("retry ReconcileOnce: %v", err)
	}
	if wrapped.bindCalls != 2 {
		t.Fatalf("bind calls after backoff = %d, want 2", wrapped.bindCalls)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] == "" {
		t.Fatal("retry did not remove gate and annotate pod")
	}
	leases = fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseActive || leases[0].PodUID != "uid-9" {
		t.Fatalf("leases after retry = %+v, want the same lease active and bound", leases)
	}
}

func TestActivateFailureKeepsGateAndRetries(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-10")
	kube := k8sfake.NewSimpleClientset(pod)
	clock := newTestClock()
	wrapped := &hookAdmissionClient{inner: fixture.client, failActivateCount: 1}
	controller := newFakeController(t, kube, wrapped, "node-a", "card-a", clock)
	if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "injected activate failure") {
		t.Fatalf("first ReconcileOnce error = %v, want activate failure", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("activate failure removed gate or annotated pod")
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].PodUID != "uid-10" {
		t.Fatalf("leases after activate failure = %+v, want one pending bound lease", leases)
	}
	clock.Advance(150 * time.Millisecond)
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("retry ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] == "" {
		t.Fatal("retry did not remove gate and annotate pod")
	}
	leases = fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseActive || leases[0].PodUID != "uid-10" {
		t.Fatalf("leases after retry = %+v, want the same lease active", leases)
	}
}

func TestStaleActivationKeepsGateAndRetries(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-11")
	kube := k8sfake.NewSimpleClientset(pod)
	clock := newTestClock()
	wrapped := &hookAdmissionClient{inner: fixture.client}
	wrapped.beforeActivate = func() {
		stale := gateTestCard()
		stale.MeasuredAtMillis = 100
		fixture.source.set([]model.Card{stale})
	}
	controller := newFakeController(t, kube, wrapped, "node-a", "card-a", clock)
	err := controller.ReconcileOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("first ReconcileOnce error = %v, want 409 activation rejection", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("stale activation removed gate or annotated pod")
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeasePending || leases[0].PodUID != "uid-11" {
		t.Fatalf("leases after stale activation = %+v, want one pending bound lease", leases)
	}
	fixture.source.set([]model.Card{gateTestCard()})
	wrapped.mu.Lock()
	wrapped.beforeActivate = nil
	wrapped.mu.Unlock()
	clock.Advance(150 * time.Millisecond)
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("retry ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] == "" {
		t.Fatal("retry after fresh card did not remove gate and annotate pod")
	}
	leases = fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseActive || leases[0].PodUID != "uid-11" {
		t.Fatalf("leases after retry = %+v, want one active bound lease", leases)
	}
}

func TestDeletedAndTerminalPodsDoNotCreateLease(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*corev1.Pod)
	}{
		{name: "deleting", mutate: func(pod *corev1.Pod) {
			now := metav1.Now()
			pod.DeletionTimestamp = &now
		}},
		{name: "succeeded", mutate: func(pod *corev1.Pod) { pod.Status.Phase = corev1.PodSucceeded }},
		{name: "failed", mutate: func(pod *corev1.Pod) { pod.Status.Phase = corev1.PodFailed }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAdmissionFixture(t)
			pod := gatedGPUPod("gpu-pod", "uid-deleted")
			tc.mutate(pod)
			kube := k8sfake.NewSimpleClientset(pod)
			controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
			if err := controller.ReconcileOnce(context.Background()); err != nil {
				t.Fatalf("ReconcileOnce: %v", err)
			}
			updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
				t.Fatal("deleting or terminal pod was mutated")
			}
			if leases := fixtureLeases(fixture); len(leases) != 0 {
				t.Fatalf("leases = %+v, want none", leases)
			}
		})
	}
}

func TestDeletedPodAfterActivationDoesNotMutateLease(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-12")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("first ReconcileOnce: %v", err)
	}
	if err := kube.CoreV1().Pods("default").Delete(context.Background(), "gpu-pod", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce after pod delete: %v", err)
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after pod delete = %+v, want one unchanged active lease", leases)
	}
}

func TestPodWithoutUIDFailsClosed(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("ReconcileOnce succeeded for pod without UID")
	}
	if leases := fixtureLeases(fixture); len(leases) != 0 {
		t.Fatalf("leases = %+v, want none", leases)
	}
}

func TestNodeDiscoveryFailsClosedAndUsesUniqueNode(t *testing.T) {
	t.Run("no nodes", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-13")
		kube := k8sfake.NewSimpleClientset(pod)
		controller := newFakeController(t, kube, fixture.client, "", "card-a", newTestClock())
		err := controller.ReconcileOnce(context.Background())
		if err == nil || !strings.Contains(err.Error(), "0 nodes") {
			t.Fatalf("ReconcileOnce error = %v, want zero-node failure", err)
		}
		updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if getErr != nil {
			t.Fatal(getErr)
		}
		if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
			t.Fatal("zero-node failure removed gate or annotated pod")
		}
		if leases := fixtureLeases(fixture); len(leases) != 0 {
			t.Fatalf("leases = %+v, want none", leases)
		}
	})

	t.Run("multiple nodes", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-14")
		nodeA := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}}
		nodeB := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-b"}}
		kube := k8sfake.NewSimpleClientset(pod, nodeA, nodeB)
		controller := newFakeController(t, kube, fixture.client, "", "card-a", newTestClock())
		err := controller.ReconcileOnce(context.Background())
		if err == nil || !strings.Contains(err.Error(), "2 nodes") {
			t.Fatalf("ReconcileOnce error = %v, want multi-node failure", err)
		}
		if leases := fixtureLeases(fixture); len(leases) != 0 {
			t.Fatalf("leases = %+v, want none", leases)
		}
	})

	t.Run("unique node", func(t *testing.T) {
		fixture := newAdmissionFixture(t)
		pod := gatedGPUPod("gpu-pod", "uid-15")
		nodeA := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}}
		kube := k8sfake.NewSimpleClientset(pod, nodeA)
		controller := newFakeController(t, kube, fixture.client, "", "card-a", newTestClock())
		if err := controller.ReconcileOnce(context.Background()); err != nil {
			t.Fatalf("ReconcileOnce: %v", err)
		}
		updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if updated.Annotations[annotationLeaseNode] != "node-a" || hasSchedulingGate(updated) {
			t.Fatalf("pod annotations = %v gates = %+v, want discovered node-a and no gate", updated.Annotations, updated.Spec.SchedulingGates)
		}
	})
}

func TestCardMismatchFailsClosed(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-16")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-missing", newTestClock())
	err := controller.ReconcileOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("ReconcileOnce error = %v, want 404 missing card", err)
	}
	updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if getErr != nil {
		t.Fatal(getErr)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("missing card removed gate or annotated pod")
	}
	if leases := fixtureLeases(fixture); len(leases) != 0 {
		t.Fatalf("leases = %+v, want none", leases)
	}
}

func TestAdmissionRequiresOwnerToken(t *testing.T) {
	fixture := newAdmissionFixture(t)
	client, err := admissionclient.New(fixture.server.URL, "wrong-token")
	if err != nil {
		t.Fatal(err)
	}
	pod := gatedGPUPod("gpu-pod", "uid-17")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err == nil {
		t.Fatal("ReconcileOnce succeeded with a wrong admission token")
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("wrong admission token removed gate or annotated pod")
	}
	if leases := fixtureLeases(fixture); len(leases) != 0 {
		t.Fatalf("leases = %+v, want none", leases)
	}
	headers := fixture.record.snapshot()
	if len(headers) == 0 || headers[0] != "Bearer wrong-token" {
		t.Fatalf("recorded Authorization headers = %v, want wrong token attempt", headers)
	}
}

func TestPatchFailureRetriesWithoutSecondLease(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-18")
	kube := k8sfake.NewSimpleClientset(pod)
	clock := newTestClock()
	var (
		patchCalls int
		mu         sync.Mutex
	)
	kube.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		mu.Lock()
		defer mu.Unlock()
		patchCalls++
		if patchCalls == 1 {
			return true, nil, errors.New("injected annotation patch failure")
		}
		return false, nil, nil
	})
	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", clock)
	if err := controller.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "injected annotation patch failure") {
		t.Fatalf("first ReconcileOnce error = %v, want patch failure", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) {
		t.Fatal("annotation patch failure removed the scheduling gate")
	}
	if leases := fixtureLeases(fixture); len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after patch failure = %+v, want one active lease", leases)
	}
	clock.Advance(150 * time.Millisecond)
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("retry ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] == "" {
		t.Fatal("retry after patch failure did not annotate and remove gate")
	}
	if leases := fixtureLeases(fixture); len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("leases after patch retry = %+v, want one active lease", leases)
	}
}
