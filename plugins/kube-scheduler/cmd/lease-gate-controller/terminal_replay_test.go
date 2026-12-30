package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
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

func TestTerminalCreateReplayResponseRetriesWithFreshRequestID(t *testing.T) {
	fixture := newAdmissionFixture(t)
	pod := gatedGPUPod("gpu-pod", "uid-replay-response")
	kube := k8sfake.NewSimpleClientset(pod)
	uid := string(pod.UID)
	baseRequestID := createRequestID(uid, "node-a", "card-a")
	terminalID := "terminal-response-lease"
	client := &terminalResponseAdmissionClient{inner: fixture.client, terminalID: terminalID}
	controller := newFakeController(t, kube, client, "node-a", "card-a", newTestClock())
	if err := controller.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce with terminal create response: %v", err)
	}
	updated, err := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasSchedulingGate(updated) {
		t.Fatal("scheduling gate remained after terminal response retry")
	}
	if leaseID := updated.Annotations[annotationLeaseID]; leaseID == "" || leaseID == terminalID {
		t.Fatalf("pod lease annotation = %q, want fresh lease distinct from %q", leaseID, terminalID)
	}
	leases := fixtureLeases(fixture)
	if len(leases) != 1 || leases[0].State != model.LeaseActive || leases[0].PodUID != uid {
		t.Fatalf("leases after terminal response retry = %+v, want one active bound lease", leases)
	}
	if client.reserveCall != 2 {
		t.Fatalf("reserve calls = %d, want 2", client.reserveCall)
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
