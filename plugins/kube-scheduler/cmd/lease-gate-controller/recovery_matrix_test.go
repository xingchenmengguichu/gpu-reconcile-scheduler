package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	admission "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
)

type observedAdmissionClient struct {
	inner admissionClient

	mu                 sync.Mutex
	reserveRequestIDs  []string
	bindRequestIDs     []string
	activateRequestIDs []string
	loseOperation      string
	lost               bool
}

func (c *observedAdmissionClient) observe(operation, requestID string, succeeded bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch operation {
	case "reserve":
		c.reserveRequestIDs = append(c.reserveRequestIDs, requestID)
	case "bind":
		c.bindRequestIDs = append(c.bindRequestIDs, requestID)
	case "activate":
		c.activateRequestIDs = append(c.activateRequestIDs, requestID)
	}
	if !succeeded || c.loseOperation != operation || c.lost {
		return false
	}
	c.lost = true
	return true
}

func (c *observedAdmissionClient) Reserve(ctx context.Context, request admission.AdmitRequest) (admission.LeaseResponse, error) {
	response, err := c.inner.Reserve(ctx, request)
	if c.observe("reserve", request.RequestID, err == nil) {
		return admission.LeaseResponse{}, errors.New("injected post-commit reserve response loss")
	}
	return response, err
}

func (c *observedAdmissionClient) BindWithRequestID(ctx context.Context, request admission.BindRequest) (admission.LeaseResponse, error) {
	response, err := c.inner.BindWithRequestID(ctx, request)
	if c.observe("bind", request.RequestID, err == nil) {
		return admission.LeaseResponse{}, errors.New("injected post-commit bind response loss")
	}
	return response, err
}

func (c *observedAdmissionClient) ActivateWithRequestID(ctx context.Context, leaseID, requestID string) (admission.LeaseResponse, error) {
	response, err := c.inner.ActivateWithRequestID(ctx, leaseID, requestID)
	if c.observe("activate", requestID, err == nil) {
		return admission.LeaseResponse{}, errors.New("injected post-commit activate response loss")
	}
	return response, err
}

func (c *observedAdmissionClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	return c.inner.StatusLeases(ctx)
}

func (c *observedAdmissionClient) requestIDs(operation string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var values []string
	switch operation {
	case "reserve":
		values = c.reserveRequestIDs
	case "bind":
		values = c.bindRequestIDs
	case "activate":
		values = c.activateRequestIDs
	}
	return append([]string(nil), values...)
}

func assertSingleActiveLeaseForPod(t *testing.T, fixture *admissionFixture, pod *corev1.Pod) model.Lease {
	t.Helper()
	leases := fixtureLeases(fixture)
	live, terminal := countLiveAndTerminalLeases(leases)
	if len(leases) != 1 || live != 1 || terminal != 0 {
		t.Fatalf("leases = %+v (live=%d terminal=%d), want one live active lease", leases, live, terminal)
	}
	record := leases[0]
	if record.State != model.LeaseActive || record.PodUID != string(pod.UID) || record.PodID != podIdentity(pod) ||
		record.Placement.Node != "node-a" || record.Placement.CardID != "card-a" {
		t.Fatalf("lease = %+v, want active lease bound to pod %q on node-a/card-a", record, pod.UID)
	}
	statusLeases, err := fixture.client.StatusLeases(context.Background())
	if err != nil {
		t.Fatalf("StatusLeases: %v", err)
	}
	statusLive, statusTerminal := countLiveAndTerminalLeases(statusLeases)
	if len(statusLeases) != 1 || statusLive != 1 || statusTerminal != 0 || statusLeases[0].ID != record.ID {
		t.Fatalf("status leases = %+v, want eventually consistent active lease %q", statusLeases, record.ID)
	}
	return record
}

func assertAllRequestIDsMatch(t *testing.T, label string, values []string, want string) {
	t.Helper()
	if len(values) == 0 {
		t.Fatalf("%s request IDs are empty", label)
	}
	for index, value := range values {
		if value != want {
			t.Fatalf("%s request ID %d = %q, want %q (all=%v)", label, index, value, want, values)
		}
	}
}

func TestReconcileRecoversAfterCommittedAdmissionResponseLoss(t *testing.T) {
	cases := []struct {
		name                  string
		operation             string
		retryMode             string
		wantStateAfterFailure model.LeaseState
		wantBoundAfterFailure bool
	}{
		{name: "reserve same controller", operation: "reserve", retryMode: "same", wantStateAfterFailure: model.LeasePending},
		{name: "reserve restarted controller", operation: "reserve", retryMode: "restarted", wantStateAfterFailure: model.LeasePending},
		{name: "bind same controller", operation: "bind", retryMode: "same", wantStateAfterFailure: model.LeasePending, wantBoundAfterFailure: true},
		{name: "bind restarted controller", operation: "bind", retryMode: "restarted", wantStateAfterFailure: model.LeasePending, wantBoundAfterFailure: true},
		{name: "activate same controller", operation: "activate", retryMode: "same", wantStateAfterFailure: model.LeaseActive, wantBoundAfterFailure: true},
		{name: "activate restarted controller", operation: "activate", retryMode: "restarted", wantStateAfterFailure: model.LeaseActive, wantBoundAfterFailure: true},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAdmissionFixture(t)
			initialRevision := fixture.store.Revision()
			pod := gatedGPUPod("gpu-pod", "uid-response-loss")
			kube := k8sfake.NewSimpleClientset(pod)
			clock := newTestClock()
			client := &observedAdmissionClient{inner: fixture.client, loseOperation: testCase.operation}
			controller := newFakeController(t, kube, client, "node-a", "card-a", clock)

			err := controller.ReconcileOnce(context.Background())
			if err == nil || !strings.Contains(err.Error(), "injected post-commit "+testCase.operation+" response loss") {
				t.Fatalf("first ReconcileOnce error = %v, want injected %s response loss", err, testCase.operation)
			}
			updated, getErr := kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			if !hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != "" {
				t.Fatalf("pod after response loss = annotations %v gates %+v, want gate retained and no lease annotation", updated.Annotations, updated.Spec.SchedulingGates)
			}
			leases := fixtureLeases(fixture)
			live, terminal := countLiveAndTerminalLeases(leases)
			if len(leases) != 1 || live != 1 || terminal != 0 {
				t.Fatalf("leases after response loss = %+v (live=%d terminal=%d), want one live lease", leases, live, terminal)
			}
			committed := leases[0]
			if committed.State != testCase.wantStateAfterFailure {
				t.Fatalf("leased state after %s response loss = %q, want %q", testCase.operation, committed.State, testCase.wantStateAfterFailure)
			}
			if testCase.wantBoundAfterFailure {
				if committed.PodUID != string(pod.UID) {
					t.Fatalf("lease after %s response loss has pod UID %q, want %q", testCase.operation, committed.PodUID, pod.UID)
				}
			} else if committed.PodUID != "" {
				t.Fatalf("lease after %s response loss unexpectedly bound pod UID %q", testCase.operation, committed.PodUID)
			}
			statusLeases, statusErr := fixture.client.StatusLeases(context.Background())
			if statusErr != nil {
				t.Fatalf("StatusLeases after response loss: %v", statusErr)
			}
			if len(statusLeases) != 1 || statusLeases[0].ID != committed.ID || statusLeases[0].State != testCase.wantStateAfterFailure {
				t.Fatalf("status leases after response loss = %+v, want committed lease %+v", statusLeases, committed)
			}

			retryClient := &observedAdmissionClient{inner: fixture.client}
			var retryController *Controller
			if testCase.retryMode == "same" {
				clock.Advance(200 * time.Millisecond)
				client.loseOperation = ""
				retryClient = client
				retryController = controller
			} else {
				retryController = newFakeController(t, kube, retryClient, "node-a", "card-a", newTestClock())
			}
			if retryErr := retryController.ReconcileOnce(context.Background()); retryErr != nil {
				t.Fatalf("%s ReconcileOnce: %v", testCase.retryMode, retryErr)
			}
			updated, getErr = kube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != committed.ID {
				t.Fatalf("pod after retry = annotations %v gates %+v, want lease %q and no gate", updated.Annotations, updated.Spec.SchedulingGates, committed.ID)
			}
			assertSingleActiveLeaseForPod(t, fixture, pod)
			if fixture.store.Revision() != initialRevision+3 {
				t.Fatalf("revision after recovery = %d, want %d (reserve, bind, activate once each)", fixture.store.Revision(), initialRevision+3)
			}

			uid := string(pod.UID)
			baseRequestID := createRequestID(uid, "node-a", "card-a")
			bindRequestID := transitionRequestID("bind", committed.ID)
			activateRequestID := transitionRequestID("activate", committed.ID)
			reserveIDs := append(client.requestIDs("reserve"), retryClient.requestIDs("reserve")...)
			bindIDs := append(client.requestIDs("bind"), retryClient.requestIDs("bind")...)
			activateIDs := append(client.requestIDs("activate"), retryClient.requestIDs("activate")...)
			if testCase.retryMode == "same" {
				reserveIDs = client.requestIDs("reserve")
				bindIDs = client.requestIDs("bind")
				activateIDs = client.requestIDs("activate")
			}
			assertAllRequestIDsMatch(t, "reserve", reserveIDs, baseRequestID)
			assertAllRequestIDsMatch(t, "bind", bindIDs, bindRequestID)
			assertAllRequestIDsMatch(t, "activate", activateIDs, activateRequestID)
			if len(activateIDs) != 1 {
				t.Fatalf("activate attempts = %d, want 1 committed transition", len(activateIDs))
			}

			converged := newFakeController(t, kube, fixture.client, "node-a", "card-a", newTestClock())
			if err := converged.ReconcileOnce(context.Background()); err != nil {
				t.Fatalf("converged ReconcileOnce: %v", err)
			}
			if fixture.store.Revision() != initialRevision+3 {
				t.Fatalf("revision after converged reconcile = %d, want %d", fixture.store.Revision(), initialRevision+3)
			}
			assertSingleActiveLeaseForPod(t, fixture, pod)
		})
	}
}

var errInjectedPodPatchResponseLoss = errors.New("injected post-commit pod patch response loss")

type postCommitPodPatchErrorKubernetes struct {
	kubernetes.Interface
	mu         sync.Mutex
	failOnCall int
	patchCalls int
	failed     bool
}

func (k *postCommitPodPatchErrorKubernetes) failAfterPatch() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.patchCalls++
	if k.patchCalls != k.failOnCall || k.failed {
		return false
	}
	k.failed = true
	return true
}

func (k *postCommitPodPatchErrorKubernetes) patchCallCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.patchCalls
}

func (k *postCommitPodPatchErrorKubernetes) CoreV1() typedcorev1.CoreV1Interface {
	return &postCommitPodPatchErrorCoreV1{CoreV1Interface: k.Interface.CoreV1(), outer: k}
}

type postCommitPodPatchErrorCoreV1 struct {
	typedcorev1.CoreV1Interface
	outer *postCommitPodPatchErrorKubernetes
}

func (c *postCommitPodPatchErrorCoreV1) Pods(namespace string) typedcorev1.PodInterface {
	return &postCommitPodPatchErrorPods{PodInterface: c.CoreV1Interface.Pods(namespace), outer: c.outer}
}

type postCommitPodPatchErrorPods struct {
	typedcorev1.PodInterface
	outer *postCommitPodPatchErrorKubernetes
}

func (p *postCommitPodPatchErrorPods) Patch(ctx context.Context, name string, patchType types.PatchType, data []byte, options metav1.PatchOptions, subresources ...string) (*corev1.Pod, error) {
	updated, err := p.PodInterface.Patch(ctx, name, patchType, data, options, subresources...)
	if err != nil {
		return nil, err
	}
	if p.outer.failAfterPatch() {
		return nil, errInjectedPodPatchResponseLoss
	}
	return updated, nil
}

func TestReconcileRecoversAfterCommittedPodPatchResponseLoss(t *testing.T) {
	cases := []struct {
		name                   string
		failOnPatchCall        int
		retryMode              string
		wantFirstErrorFragment string
		wantGateAfterFailure   bool
		wantFinalPatchCalls    int
	}{
		{name: "annotation same controller", failOnPatchCall: 1, retryMode: "same", wantFirstErrorFragment: "annotate pod", wantGateAfterFailure: true, wantFinalPatchCalls: 2},
		{name: "annotation restarted controller", failOnPatchCall: 1, retryMode: "restarted", wantFirstErrorFragment: "annotate pod", wantGateAfterFailure: true, wantFinalPatchCalls: 2},
		{name: "gate removal same controller", failOnPatchCall: 2, retryMode: "same", wantFirstErrorFragment: "remove scheduling gate", wantGateAfterFailure: false, wantFinalPatchCalls: 2},
		{name: "gate removal restarted controller", failOnPatchCall: 2, retryMode: "restarted", wantFirstErrorFragment: "remove scheduling gate", wantGateAfterFailure: false, wantFinalPatchCalls: 2},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAdmissionFixture(t)
			initialRevision := fixture.store.Revision()
			pod := gatedGPUPod("gpu-pod", "uid-pod-patch-loss")
			base := k8sfake.NewSimpleClientset(pod)
			kube := &postCommitPodPatchErrorKubernetes{Interface: base, failOnCall: testCase.failOnPatchCall}
			clock := newTestClock()
			controller := newFakeController(t, kube, fixture.client, "node-a", "card-a", clock)

			err := controller.ReconcileOnce(context.Background())
			if err == nil || !strings.Contains(err.Error(), testCase.wantFirstErrorFragment) ||
				!strings.Contains(err.Error(), errInjectedPodPatchResponseLoss.Error()) {
				t.Fatalf("first ReconcileOnce error = %v, want %q with injected patch response loss", err, testCase.wantFirstErrorFragment)
			}
			updated, getErr := base.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			leases := fixtureLeases(fixture)
			live, terminal := countLiveAndTerminalLeases(leases)
			if len(leases) != 1 || live != 1 || terminal != 0 || leases[0].State != model.LeaseActive {
				t.Fatalf("leases after patch response loss = %+v (live=%d terminal=%d), want one active lease", leases, live, terminal)
			}
			committedLease := leases[0]
			if updated.Annotations[annotationLeaseID] != committedLease.ID ||
				updated.Annotations[annotationLeaseCardID] != "card-a" ||
				updated.Annotations[annotationLeaseNode] != "node-a" {
				t.Fatalf("pod after patch response loss = annotations %v, want committed lease annotations for %q", updated.Annotations, committedLease.ID)
			}
			if hasSchedulingGate(updated) != testCase.wantGateAfterFailure {
				t.Fatalf("pod gate after patch response loss = %v, want %v", hasSchedulingGate(updated), testCase.wantGateAfterFailure)
			}
			if fixture.store.Revision() != initialRevision+3 {
				t.Fatalf("revision after patch response loss = %d, want %d", fixture.store.Revision(), initialRevision+3)
			}
			if kube.patchCallCount() != testCase.failOnPatchCall {
				t.Fatalf("patch calls after response loss = %d, want %d", kube.patchCallCount(), testCase.failOnPatchCall)
			}

			var retryController *Controller
			var retryKube kubernetes.Interface = kube
			if testCase.retryMode == "same" {
				clock.Advance(200 * time.Millisecond)
				retryController = controller
			} else {
				retryKube = base
				retryController = newFakeController(t, base, fixture.client, "node-a", "card-a", newTestClock())
			}
			if retryErr := retryController.ReconcileOnce(context.Background()); retryErr != nil {
				t.Fatalf("%s ReconcileOnce: %v", testCase.retryMode, retryErr)
			}
			updated, getErr = retryKube.CoreV1().Pods("default").Get(context.Background(), "gpu-pod", metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			if hasSchedulingGate(updated) || updated.Annotations[annotationLeaseID] != committedLease.ID {
				t.Fatalf("pod after retry = annotations %v gates %+v, want lease %q and no gate", updated.Annotations, updated.Spec.SchedulingGates, committedLease.ID)
			}
			assertSingleActiveLeaseForPod(t, fixture, pod)
			if fixture.store.Revision() != initialRevision+3 {
				t.Fatalf("revision after patch recovery = %d, want %d", fixture.store.Revision(), initialRevision+3)
			}
			if testCase.retryMode == "same" && kube.patchCallCount() != testCase.wantFinalPatchCalls {
				t.Fatalf("patch calls after same-controller retry = %d, want %d", kube.patchCallCount(), testCase.wantFinalPatchCalls)
			}

			converged := newFakeController(t, base, fixture.client, "node-a", "card-a", newTestClock())
			if err := converged.ReconcileOnce(context.Background()); err != nil {
				t.Fatalf("converged ReconcileOnce: %v", err)
			}
			if fixture.store.Revision() != initialRevision+3 {
				t.Fatalf("revision after converged reconcile = %d, want %d", fixture.store.Revision(), initialRevision+3)
			}
			assertSingleActiveLeaseForPod(t, fixture, pod)
		})
	}
}
