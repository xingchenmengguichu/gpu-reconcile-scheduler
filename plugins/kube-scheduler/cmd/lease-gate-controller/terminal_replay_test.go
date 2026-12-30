package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

// terminalReplayAdmissionClient models the admission create-replay contract:
// an existing terminal lease for a request ID returns
// *admission.TerminalLeaseError, while live leases keep normal replay
// behavior through the wrapped client.
type terminalReplayAdmissionClient struct {
	inner admissionClient
	store *lease.Store

	mu              sync.Mutex
	reserveRequests []string
}

func (c *terminalReplayAdmissionClient) Reserve(ctx context.Context, request admission.AdmitRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.reserveRequests = append(c.reserveRequests, request.RequestID)
	c.mu.Unlock()
	if c.store != nil {
		for _, record := range c.store.Manager().List() {
			if record.RequestID != request.RequestID {
				continue
			}
			switch record.State {
			case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
				return admission.LeaseResponse{}, &admission.TerminalLeaseError{Lease: admission.LeaseView{
					ID:               record.ID,
					PodID:            record.PodID,
					PodUID:           record.PodUID,
					CardID:           record.Placement.CardID,
					Node:             record.Placement.Node,
					State:            string(record.State),
					Slices:           record.Slices,
					MemoryMiB:        record.MemoryMiB,
					StartMillis:      record.StartMillis,
					ActivationMillis: record.ActivationMillis,
					EndMillis:        record.EndMillis,
				}}
			}
		}
	}
	return c.inner.Reserve(ctx, request)
}

func (c *terminalReplayAdmissionClient) BindWithRequestID(ctx context.Context, request admission.BindRequest) (admission.LeaseResponse, error) {
	return c.inner.BindWithRequestID(ctx, request)
}

func (c *terminalReplayAdmissionClient) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.inner.ActivateWithRequestID(ctx, leaseID, requestID)
}

func (c *terminalReplayAdmissionClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	return c.inner.StatusLeases(ctx)
}

func (c *terminalReplayAdmissionClient) requestIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.reserveRequests...)
}

type terminalResponseAdmissionClient struct {
	inner       admissionClient
	terminalID  string
	reserveCall int
	mu          sync.Mutex
}

func (c *terminalResponseAdmissionClient) Reserve(ctx context.Context, request admission.AdmitRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.reserveCall++
	call := c.reserveCall
	c.mu.Unlock()
	if call == 1 {
		return admission.LeaseResponse{Lease: admission.LeaseView{
			ID:          c.terminalID,
			PodID:       request.Pod.ID,
			Node:        request.Node,
			CardID:      request.CardID,
			State:       string(model.LeaseExpired),
			Slices:      request.Pod.Slices,
			MemoryMiB:   request.Pod.MemoryMiB,
			StartMillis: 1,
		}}, nil
	}
	return c.inner.Reserve(ctx, request)
}

func (c *terminalResponseAdmissionClient) BindWithRequestID(ctx context.Context, request admission.BindRequest) (admission.LeaseResponse, error) {
	return c.inner.BindWithRequestID(ctx, request)
}

func (c *terminalResponseAdmissionClient) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.inner.ActivateWithRequestID(ctx, leaseID, requestID)
}

func (c *terminalResponseAdmissionClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	return c.inner.StatusLeases(ctx)
}

type alwaysTerminalAdmissionClient struct {
	mu    sync.Mutex
	calls int
}

func (c *alwaysTerminalAdmissionClient) Reserve(context.Context, admission.AdmitRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	return admission.LeaseResponse{}, &admission.TerminalLeaseError{Lease: admission.LeaseView{
		ID:    fmt.Sprintf("terminal-%d", call),
		State: string(model.LeaseExpired),
	}}
}

func (c *alwaysTerminalAdmissionClient) BindWithRequestID(context.Context, admission.BindRequest) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected bind")
}

func (c *alwaysTerminalAdmissionClient) ActivateWithRequestID(context.Context, string, string) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected activate")
}

func (c *alwaysTerminalAdmissionClient) StatusLeases(context.Context) ([]model.Lease, error) {
	return nil, nil
}

func (c *alwaysTerminalAdmissionClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func reserveAndExpireBaseLease(t *testing.T, fixture *admissionFixture, podID, requestID string) admission.LeaseResponse {
	t.Helper()
	request := admission.AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: 1, MemoryMiB: 1024},
		Node:      "node-a",
		CardID:    "card-a",
		RequestID: requestID,
	}
	reserved, err := fixture.client.Reserve(context.Background(), request)
	if err != nil {
		t.Fatalf("Reserve base lease: %v", err)
	}
	if reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("base lease state = %q, want pending", reserved.Lease.State)
	}
	reclaimed, err := fixture.store.Reclaim(1600, 100)
	if err != nil {
		t.Fatalf("Reclaim base lease: %v", err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != reserved.Lease.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("reclaimed leases = %+v, want expired %q", reclaimed, reserved.Lease.ID)
	}
	*fixture.clock = 1600
	return reserved
}

func countLiveAndTerminalLeases(leases []model.Lease) (live, terminal int) {
	for _, record := range leases {
		switch record.State {
		case model.LeasePending, model.LeaseActive:
			live++
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			terminal++
		}
	}
	return live, terminal
}

func reserveLineageLease(t *testing.T, fixture *admissionFixture, podID, requestID string, nowMillis int64) string {
	t.Helper()
	*fixture.clock = nowMillis
	reserved, err := fixture.client.Reserve(context.Background(), admission.AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: 1, MemoryMiB: 1024},
		Node:      "node-a",
		CardID:    "card-a",
		RequestID: requestID,
	})
	if err != nil {
		t.Fatalf("Reserve lineage lease %q: %v", requestID, err)
	}
	if reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("lineage lease %q state = %q, want pending", requestID, reserved.Lease.State)
	}
	return reserved.Lease.ID
}

func expireLineageLease(t *testing.T, fixture *admissionFixture, leaseID string, nowMillis, idleAfterMillis int64) {
	t.Helper()
	reclaimed, err := fixture.store.Reclaim(nowMillis, idleAfterMillis)
	if err != nil {
		t.Fatalf("Reclaim lineage lease %q: %v", leaseID, err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != leaseID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("reclaimed leases = %+v, want expired %q", reclaimed, leaseID)
	}
	*fixture.clock = nowMillis
}

func buildTerminalCreateLineage(t *testing.T, fixture *admissionFixture, pod *corev1.Pod, terminalCount int) ([]string, string) {
	t.Helper()
	uid := string(pod.UID)
	requestID := createRequestID(uid, "node-a", "card-a")
	nowMillis := int64(1500)
	leaseIDs := make([]string, 0, terminalCount)
	for i := 0; i < terminalCount; i++ {
		leaseID := reserveLineageLease(t, fixture, podIdentity(pod), requestID, nowMillis)
		leaseIDs = append(leaseIDs, leaseID)
		expireLineageLease(t, fixture, leaseID, nowMillis+10, 10)
		nowMillis += 10
		requestID = createRequestIDAfterTerminal(uid, "node-a", "card-a", leaseID)
	}
	return leaseIDs, requestID
}

func findLeaseByID(leases []model.Lease, leaseID string) *model.Lease {
	for i := range leases {
		if leases[i].ID == leaseID {
			return &leases[i]
		}
	}
	return nil
}

func TestTerminalCreateReplayRetriesWithFreshRequestIDAfterIdleReclaim(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-replay-reclaim")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	baseRequestID := createRequestID(uid, "node-a", "card-a")
	expired := reserveAndExpireBaseLease(t, fixture, podIdentity(pod), baseRequestID)

	facade := &terminalReplayAdmissionClient{inner: fixture.client, store: fixture.store}
	controller := newFakeController(t, kube, facade, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce after idle reclaim: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate remained after terminal create replay retry")
	}
	newLeaseID := updated.Annotations[annotationLeaseID]
	if newLeaseID == "" || newLeaseID == expired.Lease.ID {
		t.Fatalf("pod lease annotation = %q, want fresh lease distinct from terminal %q", newLeaseID, expired.Lease.ID)
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 2 {
		t.Fatalf("leases after retry = %+v, want one expired and one active", leases)
	}
	live, terminal := countLiveAndTerminalLeases(leases)
	if live != 1 || terminal != 1 {
		t.Fatalf("lease counts live=%d terminal=%d, want 1 and 1", live, terminal)
	}
	foundActive := false
	for _, record := range leases {
		if record.ID == newLeaseID && record.State == model.LeaseActive && record.PodUID == uid {
			foundActive = true
		}
	}
	if !foundActive {
		t.Fatalf("leases after retry = %+v, want active bound lease %q", leases, newLeaseID)
	}
	expectedSuccessor := createRequestIDAfterTerminal(uid, "node-a", "card-a", expired.Lease.ID)
	requests := facade.requestIDs()
	if len(requests) != 2 || requests[0] != baseRequestID || requests[1] != expectedSuccessor {
		t.Fatalf("reserve request IDs = %v, want [%s %s]", requests, baseRequestID, expectedSuccessor)
	}
	text := gateMetricsText(t, controller.registry)
	for _, want := range []string{
		`lease_gate_controller_terminal_create_replays_total{outcome="retry"} 1`,
		`lease_gate_controller_terminal_create_replays_total{outcome="recovered"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
}

func TestTerminalCreateReplaySurvivesRestartWithoutDuplicateLiveLease(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-replay-restart")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	baseRequestID := createRequestID(uid, "node-a", "card-a")
	expired := reserveAndExpireBaseLease(t, fixture, podIdentity(pod), baseRequestID)
	expectedSuccessor := createRequestIDAfterTerminal(uid, "node-a", "card-a", expired.Lease.ID)

	// First process reserves a fresh successor lease, then crashes before bind
	// and Pod annotation. The gate stays in place.
	firstFacade := &terminalReplayAdmissionClient{inner: fixture.client, store: fixture.store}
	first := &hookAdmissionClient{inner: firstFacade, failBindCount: 1}
	firstController := newFakeController(t, kube, first, "node-a", "card-a", newTestClock())
	if err := firstController.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "injected bind failure") {
		t.Fatalf("first ReconcileOnce error = %v, want injected bind failure", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("crash before bind removed gate or annotated pod")
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 2 {
		t.Fatalf("leases after crash = %+v, want expired base and pending successor", leases)
	}
	live, terminal := countLiveAndTerminalLeases(leases)
	if live != 1 || terminal != 1 {
		t.Fatalf("lease counts after crash live=%d terminal=%d, want 1 and 1", live, terminal)
	}
	if requests := firstFacade.requestIDs(); len(requests) != 2 || requests[1] != expectedSuccessor {
		t.Fatalf("first process reserve request IDs = %v, want second %s", requests, expectedSuccessor)
	}

	// Restarted process repeats the same lineage: the original request ID is
	// terminal, the deterministic successor replays the live pending lease, and
	// no second live lease is created.
	restartedFacade := &terminalReplayAdmissionClient{inner: fixture.client, store: fixture.store}
	restartedController := newFakeController(t, kube, restartedFacade, "node-a", "card-a", newTestClock())
	if err := restartedController.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("restarted ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("restart did not remove the scheduling gate")
	}
	leaseID := updated.Annotations[annotationLeaseID]
	if leaseID == "" || leaseID == expired.Lease.ID {
		t.Fatalf("restart pod lease annotation = %q, want fresh active lease", leaseID)
	}
	leases = fixtureLeases(fixture)
	live, terminal = countLiveAndTerminalLeases(leases)
	if len(leases) != 2 || live != 1 || terminal != 1 {
		t.Fatalf("leases after restart = %+v (live=%d terminal=%d), want no duplicate live lease", leases, live, terminal)
	}
	if requests := restartedFacade.requestIDs(); len(requests) != 2 ||
		requests[0] != baseRequestID || requests[1] != expectedSuccessor {
		t.Fatalf("restarted reserve request IDs = %v, want [%s %s]", requests, baseRequestID, expectedSuccessor)
	}

	// Losing Pod annotations and repeating the create path still replays the
	// same live lease instead of creating another one.
	delete(updated.Annotations, annotationLeaseID)
	delete(updated.Annotations, annotationLeaseCardID)
	delete(updated.Annotations, annotationLeaseNode)
	updated.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
	if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	replayFacade := &terminalReplayAdmissionClient{inner: fixture.client, store: fixture.store}
	replayController := newFakeController(t, kube, replayFacade, "node-a", "card-a", newTestClock())
	if err := replayController.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("replay ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != leaseID {
		t.Fatalf("replay pod annotations = %v gates = %+v, want restored lease %q and no gate", updated.Annotations, updated.Spec.SchedulingGates, leaseID)
	}
	leases = fixtureLeases(fixture)
	live, terminal = countLiveAndTerminalLeases(leases)
	if len(leases) != 2 || live != 1 || terminal != 1 {
		t.Fatalf("leases after annotation replay = %+v (live=%d terminal=%d), want no duplicate live lease", leases, live, terminal)
	}
	if requests := replayFacade.requestIDs(); len(requests) != 2 ||
		requests[0] != baseRequestID || requests[1] != expectedSuccessor {
		t.Fatalf("replay reserve request IDs = %v, want [%s %s]", requests, baseRequestID, expectedSuccessor)
	}
}

func TestTerminalCreateReplayRejectsUnreplayedTerminalResponse(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-replay-response")
	kube := k8sfake.NewSimpleClientset(pod)
	terminalID := "terminal-response-lease"
	client := &terminalResponseAdmissionClient{inner: fixture.client, terminalID: terminalID}
	controller := newFakeController(t, kube, client, "node-a", "card-a", newTestClock())
	err := controller.ReconcileOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "terminal") || !strings.Contains(err.Error(), "state") {
		t.Fatalf("ReconcileOnce error = %v, want unreplayed terminal state rejection", err)
	}
	updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if getErr != nil {
		t.Fatal(getErr)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("unreplayed terminal response mutated the Pod")
	}
	if leases := fixtureLeases(fixture); len(leases) != 0 {
		t.Fatalf("unreplayed terminal response created leases: %+v", leases)
	}
	if client.reserveCall != 1 {
		t.Fatalf("reserve calls = %d, want 1", client.reserveCall)
	}
}

func TestTerminalCreateReplayRetriesAreBounded(t *testing.T) {
	client := &alwaysTerminalAdmissionClient{}
	pod := gatedGPUPod("gpu-pod", "uid-replay-bounded")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, client, "node-a", "card-a", newTestClock())
	err := controller.ReconcileOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("retry limit %d", maxTerminalCreateReplayRetries)) {
		t.Fatalf("ReconcileOnce error = %v, want bounded retry limit", err)
	}
	wantCalls := maxTerminalCreateReplayRetries + 1
	if got := client.callCount(); got != wantCalls {
		t.Fatalf("Reserve calls = %d, want %d", got, wantCalls)
	}
	updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if getErr != nil {
		t.Fatal(getErr)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("bounded terminal replay failure removed gate or annotated pod")
	}
	text := gateMetricsText(t, controller.registry)
	for _, want := range []string{
		fmt.Sprintf(`lease_gate_controller_terminal_create_replays_total{outcome="retry"} %d`, maxTerminalCreateReplayRetries),
		`lease_gate_controller_terminal_create_replays_total{outcome="exhausted"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
}

type alwaysCompactedAdmissionClient struct {
	mu    sync.Mutex
	calls int
}

func (c *alwaysCompactedAdmissionClient) Reserve(context.Context, admission.AdmitRequest) (admission.LeaseResponse, error) {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	return admission.LeaseResponse{}, &admissionclient.APIError{
		StatusCode: http.StatusConflict,
		Code:       admission.ErrorCodeRequestCompacted,
		LeaseID:    fmt.Sprintf("compacted-%d", call),
		Message:    "injected compacted request replay",
	}
}

func (c *alwaysCompactedAdmissionClient) BindWithRequestID(context.Context, admission.BindRequest) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected bind")
}

func (c *alwaysCompactedAdmissionClient) ActivateWithRequestID(context.Context, string, string) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("unexpected activate")
}

func (c *alwaysCompactedAdmissionClient) StatusLeases(context.Context) ([]model.Lease, error) {
	return nil, nil
}

func (c *alwaysCompactedAdmissionClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type interruptedBindAdmissionClient struct {
	inner        admissionClient
	afterReserve func()
}

func (c *interruptedBindAdmissionClient) Reserve(ctx context.Context, request admission.AdmitRequest) (admission.LeaseResponse, error) {
	response, err := c.inner.Reserve(ctx, request)
	if err == nil && c.afterReserve != nil {
		c.afterReserve()
	}
	return response, err
}

func (c *interruptedBindAdmissionClient) BindWithRequestID(context.Context, admission.BindRequest) (admission.LeaseResponse, error) {
	return admission.LeaseResponse{}, errors.New("injected bind interruption")
}

func (c *interruptedBindAdmissionClient) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	return c.inner.ActivateWithRequestID(ctx, leaseID, requestID)
}

func (c *interruptedBindAdmissionClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	return c.inner.StatusLeases(ctx)
}

func TestTerminalCreateReplayRecoversLongLineageThroughStatus(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-long-lineage")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	const terminalCount = 5
	terminalLeaseIDs, expectedRequestID := buildTerminalCreateLineage(t, fixture, pod, terminalCount)

	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce after long terminal lineage: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate remained after long terminal lineage recovery")
	}
	liveLeaseID := updated.Annotations[annotationLeaseID]
	if liveLeaseID == "" {
		t.Fatal("pod has no lease ID annotation after long terminal lineage recovery")
	}
	leases := fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != terminalCount+1 || live != 1 || terminal != terminalCount {
		t.Fatalf("leases after long lineage = %+v (live=%d terminal=%d), want one live and %d terminal", leases, live, terminal, terminalCount)
	}
	for _, terminalID := range terminalLeaseIDs {
		if liveLeaseID == terminalID {
			t.Fatalf("pod annotated with terminal lease %q", liveLeaseID)
		}
	}
	record := findLeaseByID(leases, liveLeaseID)
	if record == nil || record.State != model.LeaseActive || record.PodUID != uid || record.RequestID != expectedRequestID {
		t.Fatalf("live lease = %+v, want active lease %q bound to pod UID %q with request ID %q", record, liveLeaseID, uid, expectedRequestID)
	}
	text := gateMetricsText(t, controller.registry)
	for _, want := range []string{
		`lease_gate_controller_terminal_create_replays_total{outcome="retry"} 1`,
		`lease_gate_controller_terminal_create_replays_total{outcome="recovered"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, `outcome="exhausted"`) {
		t.Fatalf("long lineage unexpectedly exhausted retries:\n%s", text)
	}
}

func TestTerminalCreateReplayLongLineageSurvivesRestart(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-long-restart")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	const terminalCount = 5
	_, expectedRequestID := buildTerminalCreateLineage(t, fixture, pod, terminalCount)

	first := newFakeController(t, kube, &hookAdmissionClient{inner: fixture.client, failBindCount: 1}, "node-a", "card-a", newTestClock())
	if err := first.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "injected bind failure") {
		t.Fatalf("first ReconcileOnce error = %v, want injected bind failure", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("crash before bind removed gate or annotated pod")
	}
	leases := fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != terminalCount+1 || live != 1 || terminal != terminalCount {
		t.Fatalf("leases after crash = %+v (live=%d terminal=%d), want one pending successor", leases, live, terminal)
	}
	var pendingLease *model.Lease
	for i := range leases {
		if leases[i].State == model.LeasePending {
			pendingLease = &leases[i]
		}
	}
	if pendingLease == nil || pendingLease.RequestID != expectedRequestID || pendingLease.PodUID != "" {
		t.Fatalf("pending successor = %+v, want unbound pending lease with request ID %q", pendingLease, expectedRequestID)
	}

	restarted := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := restarted.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("restarted ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != pendingLease.ID {
		t.Fatalf("restart pod annotations = %v gates = %+v, want lease %q and no gate", updated.Annotations, updated.Spec.SchedulingGates, pendingLease.ID)
	}
	leases = fixtureLeases(fixture)
	live, terminal = countLiveAndTerminalLeases(leases)
	if len(leases) != terminalCount+1 || live != 1 || terminal != terminalCount {
		t.Fatalf("leases after restart = %+v (live=%d terminal=%d), want no duplicate live lease", leases, live, terminal)
	}
	record := findLeaseByID(leases, pendingLease.ID)
	if record == nil || record.State != model.LeaseActive || record.PodUID != uid || record.RequestID != expectedRequestID {
		t.Fatalf("restarted lease = %+v, want active lease %q bound to pod UID %q", record, pendingLease.ID, uid)
	}
}

func TestTerminalCreateReplayRecoversFromCompactedRootTombstone(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-compacted-root")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	podID := podIdentity(pod)
	rootRequestID := createRequestID(uid, "node-a", "card-a")
	rootLeaseID := reserveLineageLease(t, fixture, podID, rootRequestID, 1500)
	expireLineageLease(t, fixture, rootLeaseID, 1610, 110)
	nextRequestID := createRequestIDAfterTerminal(uid, "node-a", "card-a", rootLeaseID)
	childLeaseID := reserveLineageLease(t, fixture, podID, nextRequestID, 1610)
	expireLineageLease(t, fixture, childLeaseID, 1800, 190)
	removed, err := fixture.store.Compact(1700)
	if err != nil || removed != 1 {
		t.Fatalf("Compact root only removed=%d err=%v, want 1", removed, err)
	}
	if _, ok := fixture.store.Manager().Get(rootLeaseID); ok {
		t.Fatalf("compacted root lease %q still present", rootLeaseID)
	}
	if _, ok := fixture.store.Manager().Get(childLeaseID); !ok {
		t.Fatalf("child lease %q disappeared from compaction", childLeaseID)
	}

	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce after compacted root tombstone: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate remained after compacted root recovery")
	}
	liveLeaseID := updated.Annotations[annotationLeaseID]
	if liveLeaseID == "" || liveLeaseID == rootLeaseID || liveLeaseID == childLeaseID {
		t.Fatalf("pod lease annotation = %q, want fresh lease distinct from %q and %q", liveLeaseID, rootLeaseID, childLeaseID)
	}
	leases := fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != 2 || live != 1 || terminal != 1 {
		t.Fatalf("leases after compacted root recovery = %+v (live=%d terminal=%d), want one live and one terminal", leases, live, terminal)
	}
	expectedRequestID := createRequestIDAfterTerminal(uid, "node-a", "card-a", childLeaseID)
	record := findLeaseByID(leases, liveLeaseID)
	if record == nil || record.State != model.LeaseActive || record.PodUID != uid || record.RequestID != expectedRequestID {
		t.Fatalf("live lease = %+v, want active lease with request ID %q", record, expectedRequestID)
	}
	text := gateMetricsText(t, controller.registry)
	for _, want := range []string{
		`lease_gate_controller_terminal_create_replays_total{outcome="retry"} 1`,
		`lease_gate_controller_terminal_create_replays_total{outcome="recovered"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
}

func TestTerminalCreateReplayRecoversFromCompactedLatestTombstone(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-compacted-latest")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	podID := podIdentity(pod)
	rootRequestID := createRequestID(uid, "node-a", "card-a")
	rootLeaseID := reserveLineageLease(t, fixture, podID, rootRequestID, 1500)
	expireLineageLease(t, fixture, rootLeaseID, 1600, 100)
	childRequestID := createRequestIDAfterTerminal(uid, "node-a", "card-a", rootLeaseID)
	childLeaseID := reserveLineageLease(t, fixture, podID, childRequestID, 1600)
	expireLineageLease(t, fixture, childLeaseID, 1700, 100)
	expectedRequestID := createRequestIDAfterTerminal(uid, "node-a", "card-a", childLeaseID)
	removed, err := fixture.store.Compact(1800)
	if err != nil || removed != 2 {
		t.Fatalf("Compact lineage removed=%d err=%v, want 2", removed, err)
	}
	*fixture.clock = 1800

	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce after compacted latest tombstone: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate remained after compacted latest tombstone recovery")
	}
	liveLeaseID := updated.Annotations[annotationLeaseID]
	if liveLeaseID == "" || liveLeaseID == rootLeaseID || liveLeaseID == childLeaseID {
		t.Fatalf("pod lease annotation = %q, want fresh lease distinct from compacted lineage", liveLeaseID)
	}
	leases := fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != 1 || live != 1 || terminal != 0 {
		t.Fatalf("leases after compacted latest recovery = %+v (live=%d terminal=%d), want one live lease", leases, live, terminal)
	}
	record := findLeaseByID(leases, liveLeaseID)
	if record == nil || record.State != model.LeaseActive || record.PodUID != uid || record.RequestID != expectedRequestID {
		t.Fatalf("live lease = %+v, want active lease with request ID %q", record, expectedRequestID)
	}
	text := gateMetricsText(t, controller.registry)
	for _, want := range []string{
		`lease_gate_controller_terminal_create_replays_total{outcome="retry"} 2`,
		`lease_gate_controller_terminal_create_replays_total{outcome="recovered"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}

	// Losing Pod annotations and restarting still recovers the same live lease
	// through the tombstones without creating a second live lease.
	delete(updated.Annotations, annotationLeaseID)
	delete(updated.Annotations, annotationLeaseCardID)
	delete(updated.Annotations, annotationLeaseNode)
	updated.Spec.SchedulingGates = []corev1.PodSchedulingGate{{Name: schedulingGateName}}
	if _, err := kube.CoreV1().Pods("default").Update(context.Background(), updated, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	restarted := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := restarted.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("restarted ReconcileOnce: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != liveLeaseID {
		t.Fatalf("restart pod annotations = %v gates = %+v, want lease %q and no gate", updated.Annotations, updated.Spec.SchedulingGates, liveLeaseID)
	}
	leases = fixtureLeases(fixture)
	live, terminal = countLiveAndTerminalLeases(leases)
	if len(leases) != 1 || live != 1 || terminal != 0 {
		t.Fatalf("leases after restart = %+v (live=%d terminal=%d), want one live lease", leases, live, terminal)
	}
}

func TestCompactedCreateReplayRetriesAreBounded(t *testing.T) {
	client := &alwaysCompactedAdmissionClient{}
	pod := gatedGPUPod("gpu-pod", "uid-compacted-bounded")
	kube := k8sfake.NewSimpleClientset(pod)
	controller := newFakeController(t, kube, client, "node-a", "card-a", newTestClock())
	err := controller.ReconcileOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("retry limit %d", maxCompactedCreateReplayRetries)) {
		t.Fatalf("ReconcileOnce error = %v, want bounded retry limit", err)
	}
	wantCalls := maxCompactedCreateReplayRetries + 1
	if got := client.callCount(); got != wantCalls {
		t.Fatalf("Reserve calls = %d, want %d", got, wantCalls)
	}
	updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if getErr != nil {
		t.Fatal(getErr)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatal("bounded compacted replay failure removed gate or annotated pod")
	}
	text := gateMetricsText(t, controller.registry)
	for _, want := range []string{
		fmt.Sprintf(`lease_gate_controller_terminal_create_replays_total{outcome="retry"} %d`, maxCompactedCreateReplayRetries),
		`lease_gate_controller_terminal_create_replays_total{outcome="exhausted"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
}

func TestTerminalCreateReplayRecoversFromLongCompactedLineage(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-compacted-long")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	const terminalCount = 5
	terminalLeaseIDs, expectedRequestID := buildTerminalCreateLineage(t, fixture, pod, terminalCount)
	removed, err := fixture.store.Compact(1600)
	if err != nil || removed != terminalCount {
		t.Fatalf("Compact long lineage removed=%d err=%v, want %d", removed, err, terminalCount)
	}
	if len(fixtureLeases(fixture)) != 0 {
		t.Fatalf("leases after compacting long lineage = %+v, want none", fixtureLeases(fixture))
	}
	*fixture.clock = 1600

	controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce after long compacted lineage: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate remained after long compacted lineage recovery")
	}
	liveLeaseID := updated.Annotations[annotationLeaseID]
	if liveLeaseID == "" {
		t.Fatal("pod has no lease ID annotation after long compacted lineage recovery")
	}
	for _, terminalID := range terminalLeaseIDs {
		if liveLeaseID == terminalID {
			t.Fatalf("pod annotated with compacted terminal lease %q", liveLeaseID)
		}
	}
	leases := fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != 1 || live != 1 || terminal != 0 {
		t.Fatalf("leases after long compacted lineage = %+v (live=%d terminal=%d), want one live lease", leases, live, terminal)
	}
	record := findLeaseByID(leases, liveLeaseID)
	if record == nil || record.State != model.LeaseActive || record.PodUID != uid || record.RequestID != expectedRequestID {
		t.Fatalf("live lease = %+v, want active lease with request ID %q", record, expectedRequestID)
	}
	text := gateMetricsText(t, controller.registry)
	for _, want := range []string{
		fmt.Sprintf(`lease_gate_controller_terminal_create_replays_total{outcome="retry"} %d`, terminalCount),
		`lease_gate_controller_terminal_create_replays_total{outcome="recovered"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, `outcome="exhausted"`) {
		t.Fatalf("long compacted lineage unexpectedly exhausted retries:\n%s", text)
	}
}

func TestReserveOrphanPendingLeaseRecoversThroughIdleReclaim(t *testing.T) {
	const (
		idleAfterMillis int64 = 300
		podName               = "gpu-pod"
	)
	fixture := newAdmissionFixtureWithConfig(t, func(config *admission.Config) {
		config.MaxLiveLeasesPerCard = 1
	})
	original := gatedGPUPod(podName, "uid-orphan-original")
	kube := k8sfake.NewSimpleClientset(original)
	interrupted := &interruptedBindAdmissionClient{
		inner: fixture.client,
		afterReserve: func() {
			_ = kube.CoreV1().Pods("default").Delete(context.Background(), podName, metav1.DeleteOptions{})
		},
	}
	first := newFakeController(t, kube, interrupted, "node-a", "card-a", newTestClock())
	if err := first.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "injected bind interruption") {
		t.Fatalf("first ReconcileOnce error = %v, want injected bind interruption", err)
	}
	if _, err := kube.CoreV1().Pods("default").Get(context.Background(), podName, metav1.GetOptions{}); err == nil {
		t.Fatal("original pod still exists after reserve interruption")
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 {
		t.Fatalf("leases after reserve interruption = %+v, want one unbound pending lease", leases)
	}
	orphan := leases[0]
	if orphan.State != model.LeasePending || orphan.PodUID != "" || orphan.RequestID != createRequestID("uid-orphan-original", "node-a", "card-a") {
		t.Fatalf("orphan lease = %+v, want unbound pending lease for original pod request", orphan)
	}

	// A restarted controller with no Pod must not create or mutate leases.
	restarted := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := restarted.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("restarted ReconcileOnce without pod: %v", err)
	}
	if leases := fixtureLeases(fixture); len(leases) != 1 || leases[0].ID != orphan.ID {
		t.Fatalf("leases after restart without pod = %+v, want unchanged orphan %q", leases, orphan.ID)
	}

	// A replacement Pod with the same name and a new UID is blocked by the
	// active-loop one-live-lease bound until idle reclaim expires the orphan.
	replacement := gatedGPUPod(podName, "uid-orphan-replacement")
	if _, err := kube.CoreV1().Pods("default").Create(context.Background(), replacement, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	blocked := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := blocked.ReconcileOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "card_occupied") {
		t.Fatalf("replacement ReconcileOnce error = %v, want card_occupied rejection while orphan is live", err)
	}
	leases = fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != 1 || live != 1 || terminal != 0 || leases[0].ID != orphan.ID || leases[0].State != model.LeasePending {
		t.Fatalf("leases after blocked replacement = %+v (live=%d terminal=%d), want only orphan %q", leases, live, terminal, orphan.ID)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), podName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
		t.Fatalf("replacement pod was mutated while orphan occupied the card: gates=%+v annotations=%v", updated.Spec.SchedulingGates, updated.Annotations)
	}

	if reclaimed, err := fixture.store.Reclaim(1500+idleAfterMillis-1, idleAfterMillis); err != nil || len(reclaimed) != 0 {
		t.Fatalf("reclaim before idle bound = %+v err=%v, want none", reclaimed, err)
	}
	*fixture.clock = 1500 + idleAfterMillis
	reclaimed, err := fixture.store.Reclaim(1500+idleAfterMillis, idleAfterMillis)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].ID != orphan.ID || reclaimed[0].State != model.LeaseExpired {
		t.Fatalf("reclaim at idle bound = %+v err=%v, want expired orphan %q", reclaimed, err, orphan.ID)
	}

	recovery := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := recovery.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("recovery ReconcileOnce after idle reclaim: %v", err)
	}
	updated, err = kube.CoreV1().Pods("default").Get(context.Background(), podName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	replacementLeaseID := updated.Annotations[annotationLeaseID]
	if hasSchedulingGate(updated) || replacementLeaseID == "" || replacementLeaseID == orphan.ID {
		t.Fatalf("replacement pod after reclaim = annotations %v gates %+v, want new lease distinct from orphan %q", updated.Annotations, updated.Spec.SchedulingGates, orphan.ID)
	}
	leases = fixtureLeases(fixture)
	live, terminal = countLiveAndTerminalLeases(leases)
	if len(leases) != 2 || live != 1 || terminal != 1 {
		t.Fatalf("leases after reclaim recovery = %+v (live=%d terminal=%d), want one live and one terminal", leases, live, terminal)
	}
	expiredOrphan := findLeaseByID(leases, orphan.ID)
	if expiredOrphan == nil || expiredOrphan.State != model.LeaseExpired {
		t.Fatalf("orphan lease after reclaim = %+v, want expired", expiredOrphan)
	}
	active := findLeaseByID(leases, replacementLeaseID)
	if active == nil || active.State != model.LeaseActive || active.PodUID != "uid-orphan-replacement" ||
		active.RequestID != createRequestID("uid-orphan-replacement", "node-a", "card-a") {
		t.Fatalf("replacement lease = %+v, want active lease bound to replacement pod", active)
	}
	revision := fixture.store.Revision()
	afterRestart := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
	if err := afterRestart.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("restart ReconcileOnce after replacement active: %v", err)
	}
	leases = fixtureLeases(fixture)
	live, terminal = countLiveAndTerminalLeases(leases)
	if len(leases) != 2 || live != 1 || terminal != 1 || findLeaseByID(leases, replacementLeaseID) == nil {
		t.Fatalf("leases after restart = %+v (live=%d terminal=%d), want unchanged replacement lease %q", leases, live, terminal, replacementLeaseID)
	}
	if fixture.store.Revision() != revision {
		t.Fatalf("restart without pending pod work changed revision from %d to %d", revision, fixture.store.Revision())
	}
}
