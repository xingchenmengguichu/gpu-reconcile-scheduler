package main

import (
	"context"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func leaseMetricsText(t *testing.T, registry *metrics.Registry) string {
	t.Helper()
	var out strings.Builder
	if err := registry.WritePrometheus(&out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestRunRequiresExplicitStrictEvidenceScope(t *testing.T) {
	base := []string{"-admission-url=http://127.0.0.1:1", "-require-terminal-evidence=true"}
	if err := run(base); err == nil || !strings.Contains(err.Error(), "device-release-observer") {
		t.Fatalf("run without observer error=%v, want explicit scope refusal", err)
	}
	invalid := []string{"-admission-url=http://127.0.0.1:1", "-device-release-observer=claim"}
	if err := run(invalid); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("run with unsupported observer error=%v, want unsupported refusal", err)
	}
}

func TestReconcileOnceStrictEvidenceBlocksThenSendsObserverEvidence(t *testing.T) {
	agent, err := leaseagent.New(leaseagent.Policy{RequireTerminalEvidence: true})
	if err != nil {
		t.Fatal(err)
	}
	lease := testLease("lease-1", "uid-1", model.LeaseActive)
	lease.DeviceID = "node-a/gpu-0"
	lease.ClaimID = "ns/claim"
	source := &staticPodSource{}
	source.set(leaseagent.PodObservation{Namespace: "ns", Name: "pod", UID: "uid-1", Phase: leaseagent.PodSucceeded})
	client := &keyedLeaseClient{status: func(context.Context) ([]model.Lease, error) {
		return []model.Lease{lease}, nil
	}}
	registry := metrics.New()
	if err := reconcileOnce(context.Background(), source, client, agent, 1_000, registry); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("blocked strict reconcile called client: %+v", client.calls)
	}
	text := leaseMetricsText(t, registry)
	for _, want := range []string{
		`lease_controller_evidence_blocked_total{action="complete",reason="device_release_unconfirmed"} 1`,
		`lease_controller_actions_total{action="complete",outcome="blocked"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}

	agent.SetDeviceReleaseObserver(func(l model.Lease) bool { return l.ID == "lease-1" })
	if err := reconcileOnce(context.Background(), source, client, agent, 2_000, registry); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete {
		t.Fatalf("released strict reconcile calls = %+v, want one complete", client.calls)
	}
	ev := client.calls[0].Evidence
	if ev == nil || !ev.PodGone || !ev.DeviceReleased || ev.ObservedAtMillis != 2_000 {
		t.Fatalf("complete evidence = %+v, want both facts observed at 2000", ev)
	}
}

func TestReconcileOnceStrictEvidencePendingAbortKeepsLegacyCall(t *testing.T) {
	agent, err := leaseagent.New(leaseagent.Policy{RequireTerminalEvidence: true})
	if err != nil {
		t.Fatal(err)
	}
	lease := testLease("lease-pending", "uid-pending", model.LeasePending)
	lease.DeviceID = "node-a/gpu-0"
	source := &staticPodSource{}
	source.set(leaseagent.PodObservation{UID: "uid-pending", Phase: leaseagent.PodFailed})
	client := &keyedLeaseClient{status: func(context.Context) ([]model.Lease, error) {
		return []model.Lease{lease}, nil
	}}
	registry := metrics.New()
	if err := reconcileOnce(context.Background(), source, client, agent, 1_000, registry); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort || client.calls[0].Evidence != nil {
		t.Fatalf("pending strict abort calls = %+v, want legacy abort without evidence", client.calls)
	}
	if text := leaseMetricsText(t, registry); strings.Contains(text, "lease_controller_evidence_blocked_total") {
		t.Fatalf("pending abort reported evidence block:\n%s", text)
	}
}

func TestReconcileOnceLegacyEvidenceModeUnchanged(t *testing.T) {
	agent, err := leaseagent.New(leaseagent.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	lease := testLease("lease-1", "uid-1", model.LeaseActive)
	lease.DeviceID = "node-a/gpu-0"
	source := &staticPodSource{}
	source.set(leaseagent.PodObservation{UID: "uid-1", Phase: leaseagent.PodSucceeded})
	client := &keyedLeaseClient{status: func(context.Context) ([]model.Lease, error) {
		return []model.Lease{lease}, nil
	}}
	if err := reconcileOnce(context.Background(), source, client, agent, 1_000, nil); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete || client.calls[0].Evidence != nil {
		t.Fatalf("legacy reconcile calls = %+v, want complete without evidence", client.calls)
	}
}
