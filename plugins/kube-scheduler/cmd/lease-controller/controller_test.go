package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"net/http/httptest"
	"sync"
)

type staticPodSource struct {
	mu    sync.Mutex
	items []leaseagent.PodObservation
}

func (s *staticPodSource) ListPods(context.Context) ([]leaseagent.PodObservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]leaseagent.PodObservation(nil), s.items...), nil
}

func (s *staticPodSource) set(items ...leaseagent.PodObservation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append([]leaseagent.PodObservation(nil), items...)
}

type keyedLeaseClient struct {
	errs             map[string]error
	calls            []leaseagent.Action
	heartbeat        func(context.Context, string, string) (model.Lease, error)
	complete         func(context.Context, string, string) (model.Lease, error)
	abort            func(context.Context, string, string) (model.Lease, error)
	completeEvidence func(context.Context, string, string, lease.TerminalEvidence) (model.Lease, error)
	abortEvidence    func(context.Context, string, string, lease.TerminalEvidence) (model.Lease, error)
	status           func(context.Context) ([]model.Lease, error)
}

func (c *keyedLeaseClient) StatusLeases(ctx context.Context) ([]model.Lease, error) {
	if c.status != nil {
		return c.status(ctx)
	}
	return nil, nil
}

func (c *keyedLeaseClient) HeartbeatLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	c.calls = append(c.calls, leaseagent.Action{Kind: leaseagent.ActionHeartbeat, LeaseID: leaseID, RequestID: requestID})
	if c.heartbeat != nil {
		return c.heartbeat(ctx, leaseID, requestID)
	}
	return model.Lease{}, c.errs[requestID]
}

func (c *keyedLeaseClient) CompleteLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	c.calls = append(c.calls, leaseagent.Action{Kind: leaseagent.ActionComplete, LeaseID: leaseID, RequestID: requestID})
	if c.complete != nil {
		return c.complete(ctx, leaseID, requestID)
	}
	return model.Lease{}, c.errs[requestID]
}

func (c *keyedLeaseClient) AbortLeaseWithRequestID(ctx context.Context, leaseID, requestID string) (model.Lease, error) {
	c.calls = append(c.calls, leaseagent.Action{Kind: leaseagent.ActionAbort, LeaseID: leaseID, RequestID: requestID})
	if c.abort != nil {
		return c.abort(ctx, leaseID, requestID)
	}
	return model.Lease{}, c.errs[requestID]
}

func (c *keyedLeaseClient) CompleteLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	c.calls = append(c.calls, leaseagent.Action{
		Kind: leaseagent.ActionComplete, LeaseID: leaseID, RequestID: requestID, Evidence: &evidence,
	})
	if c.completeEvidence != nil {
		return c.completeEvidence(ctx, leaseID, requestID, evidence)
	}
	if c.complete != nil {
		return c.complete(ctx, leaseID, requestID)
	}
	return model.Lease{}, c.errs[requestID]
}

func (c *keyedLeaseClient) AbortLeaseWithEvidence(ctx context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	c.calls = append(c.calls, leaseagent.Action{
		Kind: leaseagent.ActionAbort, LeaseID: leaseID, RequestID: requestID, Evidence: &evidence,
	})
	if c.abortEvidence != nil {
		return c.abortEvidence(ctx, leaseID, requestID, evidence)
	}
	if c.abort != nil {
		return c.abort(ctx, leaseID, requestID)
	}
	return model.Lease{}, c.errs[requestID]
}

func testLease(id, uid string, state model.LeaseState) model.Lease {
	return model.Lease{
		ID: id, PodID: "ns/pod", PodUID: uid,
		Placement: model.Placement{Node: "node-a", CardID: "card-a"},
		State:     state, StartMillis: 100, LastActiveMillis: 100,
	}
}

func TestReconcileOnceExecutesLifecycleActions(t *testing.T) {
	agent, err := leaseagent.New(leaseagent.Policy{HeartbeatIntervalMillis: 1_000, RetryBaseMillis: 100, RetryMaxMillis: 400})
	if err != nil {
		t.Fatal(err)
	}
	lease := testLease("lease-1", "uid-1", model.LeaseActive)
	source := &staticPodSource{}
	source.set(leaseagent.PodObservation{UID: "uid-1", Phase: leaseagent.PodRunning})
	client := &keyedLeaseClient{status: func(context.Context) ([]model.Lease, error) {
		return []model.Lease{lease}, nil
	}}
	if err := reconcileOnce(context.Background(), source, client, agent, 1_100, nil); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionHeartbeat {
		t.Fatalf("first pass calls = %+v, want heartbeat", client.calls)
	}
	if err := reconcileOnce(context.Background(), source, client, agent, 1_100, nil); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 {
		t.Fatalf("second pass before interval added calls: %+v", client.calls)
	}
	source.set(leaseagent.PodObservation{UID: "uid-1", Phase: leaseagent.PodSucceeded})
	if err := reconcileOnce(context.Background(), source, client, agent, 2_000, nil); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 2 || client.calls[1].Kind != leaseagent.ActionComplete {
		t.Fatalf("terminal pass calls = %+v, want complete", client.calls)
	}
}

func TestReconcileOnceRetriesSameActionAfterError(t *testing.T) {
	agent, err := leaseagent.New(leaseagent.Policy{HeartbeatIntervalMillis: 10_000, RetryBaseMillis: 100, RetryMaxMillis: 400})
	if err != nil {
		t.Fatal(err)
	}
	lease := testLease("lease-1", "uid-1", model.LeaseActive)
	source := &staticPodSource{}
	source.set(leaseagent.PodObservation{UID: "uid-1", Phase: leaseagent.PodFailed})
	source2 := &staticPodSource{}
	source2.set(leaseagent.PodObservation{UID: "uid-1", Phase: leaseagent.PodRunning})
	client := &keyedLeaseClient{
		status: func(context.Context) ([]model.Lease, error) { return []model.Lease{lease}, nil },
		errs:   map[string]error{},
	}
	// First pass: abort fails; the same request ID must be retried after backoff.
	fail := errors.New("transient")
	client.abort = func(_ context.Context, _, requestID string) (model.Lease, error) {
		if len(client.calls) == 1 {
			return model.Lease{}, fail
		}
		return model.Lease{}, nil
	}
	if err := reconcileOnce(context.Background(), source, client, agent, 1_000, nil); err != nil {
		t.Fatal(err)
	}
	first := client.calls[0]
	if first.Kind != leaseagent.ActionAbort {
		t.Fatalf("first call = %+v, want abort", first)
	}
	if err := reconcileOnce(context.Background(), source, client, agent, 1_050, nil); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 {
		t.Fatalf("retried before backoff: %+v", client.calls)
	}
	if err := reconcileOnce(context.Background(), source, client, agent, 1_100, nil); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 2 {
		t.Fatalf("calls after backoff = %+v, want retry", client.calls)
	}
	if client.calls[1] != first {
		t.Fatalf("retry changed action: got %+v, want %+v", client.calls[1], first)
	}
	_ = source2
}

func TestReconcileOnceStatusErrorDoesNotAct(t *testing.T) {
	agent, _ := leaseagent.New(leaseagent.Policy{})
	source := &staticPodSource{}
	source.set(leaseagent.PodObservation{UID: "uid-1", Phase: leaseagent.PodRunning})
	client := &keyedLeaseClient{status: func(context.Context) ([]model.Lease, error) { return nil, errors.New("status unavailable") }}
	if err := reconcileOnce(context.Background(), source, client, agent, 1_000, nil); err == nil {
		t.Fatal("reconcileOnce succeeded with failing status")
	}
	if len(client.calls) != 0 {
		t.Fatalf("actions executed despite status failure: %+v", client.calls)
	}
}

func TestObservePod(t *testing.T) {
	now := metav1.NewTime(time.UnixMilli(1_000))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "ns", Name: "pod", UID: types.UID("uid-1"), DeletionTimestamp: &now,
			Annotations: map[string]string{
				leaseagent.AnnotationLeaseID:     "lease-1",
				leaseagent.AnnotationLeaseCardID: "card-a",
				leaseagent.AnnotationLeaseNode:   "node-a",
			},
		},
		Spec:   corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	got := observePod(pod)
	if got.Namespace != "ns" || got.Name != "pod" || got.UID != "uid-1" || got.NodeName != "node-a" ||
		got.Phase != leaseagent.PodRunning || !got.Deleting ||
		got.LeaseID != "lease-1" || got.LeaseCardID != "card-a" || got.LeaseNode != "node-a" {
		t.Fatalf("observePod = %+v", got)
	}
	if got := observePod(&corev1.Pod{}); got.Phase != leaseagent.PodUnknown {
		t.Fatalf("empty phase = %q, want Unknown", got.Phase)
	}
}

func TestReconcileOnceAgainstRealAdmissionHTTP(t *testing.T) {
	var (
		clockMu sync.Mutex
		now     int64 = 1_000
	)
	getNow := func() int64 {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:             store,
		Gate:              reconcile.Gate{Disabled: true},
		AllowRequestCards: true,
		Devices: admission.StaticDeviceSource{
			{PoolID: "node-a", DeviceID: "gpu-0", CardID: "card-a", PartitionID: "part-0"},
		},
		Now: getNow,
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
	card := protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1_000,
	}
	ctx := context.Background()
	resp, err := client.Reserve(ctx, admission.AdmitRequest{
		Pod: protocol.Pod{
			ID: "ns/pod", PodUID: "uid-1", Slices: 1, MemoryMiB: 1024, DurationMillis: 5_000,
		},
		Card: card, DeviceID: "gpu-0", PartitionID: "part-0", RequestID: "create-1",
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if resp.Lease.PodUID != "uid-1" || resp.Lease.DeviceID != "node-a/gpu-0" || resp.Lease.PartitionID != "part-0" ||
		resp.Lease.DurationMillis != 5_000 {
		t.Fatalf("created lease fields = %+v", resp.Lease)
	}
	leaseID := resp.Lease.ID
	activateResp, err := client.ActivateWithRequestID(ctx, leaseID, "activate-1")
	if err != nil {
		t.Fatalf("Activate: %v", err)
	}
	if activateResp.Lease.State != string(model.LeaseActive) {
		t.Fatalf("activated state = %q", activateResp.Lease.State)
	}
	agent, err := leaseagent.New(leaseagent.Policy{HeartbeatIntervalMillis: 1_000, MissingGraceMillis: 10_000})
	if err != nil {
		t.Fatal(err)
	}
	source := &staticPodSource{}
	source.set(leaseagent.PodObservation{Namespace: "ns", Name: "pod", UID: "uid-1", Phase: leaseagent.PodRunning})
	if err := reconcileOnce(ctx, source, client, agent, getNow(), nil); err != nil {
		t.Fatalf("reconcile running: %v", err)
	}
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		t.Fatalf("StatusLeases: %v", err)
	}
	if len(leases) != 1 || leases[0].LastActiveMillis != 1_000 {
		t.Fatalf("after first heartbeat leases = %+v", leases)
	}
	clockMu.Lock()
	now = 2_000
	clockMu.Unlock()
	if err := reconcileOnce(ctx, source, client, agent, getNow(), nil); err != nil {
		t.Fatalf("reconcile heartbeat: %v", err)
	}
	leases, _ = client.StatusLeases(ctx)
	if leases[0].LastActiveMillis != 2_000 {
		t.Fatalf("heartbeat did not advance last active: %+v", leases[0])
	}
	clockMu.Lock()
	now = 2_500
	clockMu.Unlock()
	source.set(leaseagent.PodObservation{Namespace: "ns", Name: "pod", UID: "uid-1", Phase: leaseagent.PodSucceeded})
	if err := reconcileOnce(ctx, source, client, agent, getNow(), nil); err != nil {
		t.Fatalf("reconcile succeeded: %v", err)
	}
	leases, _ = client.StatusLeases(ctx)
	if len(leases) != 1 || leases[0].State != model.LeaseReleased || leases[0].EndMillis != 2_500 {
		t.Fatalf("completed lease = %+v", leases)
	}
}
