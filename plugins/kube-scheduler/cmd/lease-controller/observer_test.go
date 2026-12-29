package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func observerPod(uid, leaseID, cardID, node string, phase leaseagent.PodPhase) leaseagent.PodObservation {
	return leaseagent.PodObservation{
		Namespace:   "default",
		Name:        "pod-" + uid,
		UID:         uid,
		NodeName:    node,
		Phase:       phase,
		LeaseID:     leaseID,
		LeaseCardID: cardID,
		LeaseNode:   node,
	}
}

func observerAgent(t *testing.T, source leaseagent.DeviceReleaseSource, policy leaseagent.Policy) *leaseagent.Agent {
	t.Helper()
	policy.RequireTerminalEvidence = true
	agent, err := leaseagent.New(policy)
	if err != nil {
		t.Fatal(err)
	}
	agent.SetDeviceReleaseSource(source)
	return agent
}

func TestObserverReconcileRequiresPodGoneAndIndependentRelease(t *testing.T) {
	releaseSource := leaseagent.NewStaticDeviceReleaseSource()
	agent := observerAgent(t, releaseSource, leaseagent.Policy{MissingGraceMillis: 500})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, agent, registry)
	pod := observerPod("uid-1", "lease-1", "card-a", "node-a", leaseagent.PodRunning)

	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("running pod calls = %+v, want none", client.calls)
	}

	succeeded := pod
	succeeded.Phase = leaseagent.PodSucceeded
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{succeeded}, 1_100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("pod-gone without device release calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="device_release_unconfirmed"`) {
		t.Fatalf("metrics missing device release block:\n%s", text)
	}

	releaseSource.SetRelease("lease-1", 0)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{succeeded}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete {
		t.Fatalf("released complete calls = %+v, want one complete", client.calls)
	}
	ev := client.calls[0].Evidence
	if ev == nil || !ev.PodGone || !ev.DeviceReleased || ev.ObservedAtMillis != 1_200 ||
		ev.LeaseID != "lease-1" || ev.PodUID != "uid-1" || ev.CardID != "card-a" ||
		ev.Node != "node-a" || ev.Reason != "pod_succeeded" {
		t.Fatalf("observer evidence = %+v, want complete matching identity", ev)
	}
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{succeeded}, 1_300); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 {
		t.Fatalf("repeated reconcile after completion calls = %+v, want no duplicate", client.calls)
	}
}

func TestObserverReconcileMissingPodGraceAndDelayedRelease(t *testing.T) {
	releaseSource := leaseagent.NewStaticDeviceReleaseSource()
	agent := observerAgent(t, releaseSource, leaseagent.Policy{MissingGraceMillis: 500})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, agent, nil)
	pod := observerPod("uid-missing", "lease-missing", "card-a", "node-a", leaseagent.PodRunning)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if err := observer.Reconcile(context.Background(), nil, 1_100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("missing pod during grace calls = %+v, want none", client.calls)
	}
	releaseSource.SetRelease("lease-missing", 0)
	if err := observer.Reconcile(context.Background(), nil, 1_599); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("missing pod before grace deadline calls = %+v, want none", client.calls)
	}
	if err := observer.Reconcile(context.Background(), nil, 1_600); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort ||
		client.calls[0].Evidence == nil || client.calls[0].Evidence.Reason != "pod_missing" {
		t.Fatalf("missing pod after grace calls = %+v, want abort with evidence", client.calls)
	}
	if client.calls[0].Evidence.PodUID != "uid-missing" || client.calls[0].Evidence.LeaseID != "lease-missing" {
		t.Fatalf("missing pod evidence = %+v", client.calls[0].Evidence)
	}
}

func TestObserverReconcileRejectsIncompleteOrMismatchedIdentity(t *testing.T) {
	releaseSource := leaseagent.NewStaticDeviceReleaseSource()
	releaseSource.SetRelease("lease-a", 0)
	releaseSource.SetRelease("lease-b", 0)
	agent := observerAgent(t, releaseSource, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, agent, registry)

	incomplete := observerPod("uid-incomplete", "lease-incomplete", "card-a", "node-a", leaseagent.PodSucceeded)
	incomplete.LeaseNode = ""
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{incomplete}, 1_000); err != nil {
		t.Fatal(err)
	}
	nodeMismatch := observerPod("uid-mismatch", "lease-a", "card-a", "node-a", leaseagent.PodSucceeded)
	nodeMismatch.NodeName = "node-b"
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{nodeMismatch}, 1_100); err != nil {
		t.Fatal(err)
	}
	first := observerPod("uid-dup-1", "lease-dup", "card-a", "node-a", leaseagent.PodSucceeded)
	second := observerPod("uid-dup-2", "lease-dup", "card-a", "node-a", leaseagent.PodSucceeded)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{first, second}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("identity mismatch calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="identity_mismatch"`) {
		t.Fatalf("metrics missing identity mismatch:\n%s", text)
	}
}

func TestObserverReconcileRetriesSameEvidenceAndDoesNotDoubleSend(t *testing.T) {
	releaseSource := leaseagent.NewStaticDeviceReleaseSource()
	releaseSource.SetRelease("lease-retry", 0)
	agent := observerAgent(t, releaseSource, leaseagent.Policy{
		MissingGraceMillis: 100, RetryBaseMillis: 100, RetryMaxMillis: 400,
	})
	failing := &retryEvidenceClient{failures: 1}
	observer := newObserverReconciler(failing, agent, nil)
	pod := observerPod("uid-retry", "lease-retry", "card-a", "node-a", leaseagent.PodSucceeded)
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_000); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 1 {
		t.Fatalf("first retry calls = %+v, want one", failing.calls)
	}
	first := failing.calls[0]
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_050); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 1 {
		t.Fatalf("retry during backoff calls = %+v, want no new call", failing.calls)
	}
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_100); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 2 {
		t.Fatalf("retry after backoff calls = %+v, want retry", failing.calls)
	}
	second := failing.calls[1]
	if second.Kind != first.Kind || second.LeaseID != first.LeaseID || second.RequestID != first.RequestID ||
		first.Evidence == nil || second.Evidence == nil || *first.Evidence != *second.Evidence {
		t.Fatalf("retry changed action: got %+v, want %+v", second, first)
	}
	if err := observer.Reconcile(context.Background(), []leaseagent.PodObservation{pod}, 1_200); err != nil {
		t.Fatal(err)
	}
	if len(failing.calls) != 2 {
		t.Fatalf("reconcile after success calls = %+v, want no duplicate", failing.calls)
	}
}

type retryEvidenceClient struct {
	mu       sync.Mutex
	failures int
	calls    []leaseagent.Action
}

func (c *retryEvidenceClient) record(action leaseagent.Action) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, action)
	if c.failures > 0 {
		c.failures--
		return errors.New("transient admission failure")
	}
	return nil
}

func (c *retryEvidenceClient) CompleteLeaseWithEvidence(_ context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	return model.Lease{}, c.record(leaseagent.Action{
		Kind: leaseagent.ActionComplete, LeaseID: leaseID, RequestID: requestID, Evidence: &evidence,
	})
}

func (c *retryEvidenceClient) AbortLeaseWithEvidence(_ context.Context, leaseID, requestID string, evidence lease.TerminalEvidence) (model.Lease, error) {
	return model.Lease{}, c.record(leaseagent.Action{
		Kind: leaseagent.ActionAbort, LeaseID: leaseID, RequestID: requestID, Evidence: &evidence,
	})
}
