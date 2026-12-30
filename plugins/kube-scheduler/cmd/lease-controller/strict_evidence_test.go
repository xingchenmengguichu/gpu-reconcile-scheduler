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

func TestRunRequiresRoleSpecificObserverConfiguration(t *testing.T) {
	if err := run([]string{"-admission-url=http://127.0.0.1:1", "-role=invalid"}); err == nil || !strings.Contains(err.Error(), "unsupported -role") {
		t.Fatalf("run with invalid role error=%v, want unsupported role refusal", err)
	}
	if err := run([]string{"-admission-url=http://127.0.0.1:1", "-role=observer"}); err == nil || !strings.Contains(err.Error(), "device-release-snapshot") {
		t.Fatalf("run observer without snapshot error=%v, want device-release-snapshot refusal", err)
	}
	if err := run([]string{
		"-admission-url=http://127.0.0.1:1", "-role=observer",
		"-device-release-snapshot=/tmp/telemetry.json",
	}); err == nil || !strings.Contains(err.Error(), "device-release-source") {
		t.Fatalf("run observer without declared source error=%v, want device-release-source refusal", err)
	}
	if err := run([]string{
		"-admission-url=http://127.0.0.1:1", "-role=observer",
		"-device-release-snapshot=/tmp/telemetry.json", "-device-release-source=bogus",
	}); err == nil || !strings.Contains(err.Error(), "device-release-source") {
		t.Fatalf("run observer with invalid declared source error=%v, want device-release-source refusal", err)
	}
	if err := run([]string{
		"-admission-url=http://127.0.0.1:1", "-role=observer",
		"-device-release-snapshot=/tmp/telemetry.json", "-device-release-source=static-capacity",
		"-device-release-max-age=0s",
	}); err == nil || !strings.Contains(err.Error(), "device-release-max-age") {
		t.Fatalf("run observer with zero max age error=%v, want max age refusal", err)
	}
	if err := run([]string{
		"-admission-url=http://127.0.0.1:1", "-role=observer",
		"-device-release-snapshot=/tmp/telemetry.json", "-device-release-source=static-capacity",
		"-device-release-baseline-used-mib=-1",
	}); err == nil || !strings.Contains(err.Error(), "baselines") {
		t.Fatalf("run observer with negative baseline error=%v, want baseline refusal", err)
	}
	if err := run([]string{
		"-admission-url=http://127.0.0.1:1", "-role=observer",
		"-device-release-snapshot=/tmp/telemetry.json", "-device-release-source=static-capacity",
	}); err == nil || !strings.Contains(err.Error(), "lease-read-url") {
		t.Fatalf("run observer without lease-read-url error=%v, want read URL refusal", err)
	}
}

func TestReconcileOnceStrictEvidenceBlocksUntilIndependentRelease(t *testing.T) {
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

	releaseSource := leaseagent.NewStaticDeviceReleaseSource()
	releaseSource.SetRelease("lease-1", 0)
	agent.SetDeviceReleaseSource(releaseSource)
	if err := reconcileOnce(context.Background(), source, client, agent, 2_000, registry); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete {
		t.Fatalf("released strict reconcile calls = %+v, want one complete", client.calls)
	}
	ev := client.calls[0].Evidence
	if ev == nil || !ev.PodGone || !ev.DeviceReleased || ev.ObservedAtMillis != 2_000 ||
		ev.LeaseID != "lease-1" || ev.PodUID != "uid-1" || ev.CardID != "card-a" ||
		ev.Node != "node-a" || ev.DeviceID != "node-a/gpu-0" {
		t.Fatalf("complete evidence = %+v, want both facts and matching identity", ev)
	}
}

func TestReconcileOnceStrictEvidenceBoundPendingRequiresRelease(t *testing.T) {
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
	if len(client.calls) != 0 {
		t.Fatalf("blocked bound pending reconcile calls = %+v, want none", client.calls)
	}
	text := leaseMetricsText(t, registry)
	if !strings.Contains(text, `lease_controller_evidence_blocked_total{action="abort",reason="device_release_unconfirmed"} 1`) {
		t.Fatalf("bound pending abort did not report evidence block:\n%s", text)
	}

	releaseSource := leaseagent.NewStaticDeviceReleaseSource()
	releaseSource.SetRelease("lease-pending", 1_500)
	agent.SetDeviceReleaseSource(releaseSource)
	if err := reconcileOnce(context.Background(), source, client, agent, 2_000, registry); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionAbort || client.calls[0].Evidence == nil {
		t.Fatalf("released bound pending calls = %+v, want abort with evidence", client.calls)
	}
	ev := client.calls[0].Evidence
	if !ev.PodGone || !ev.DeviceReleased || ev.ObservedAtMillis != 1_500 ||
		ev.PodGoneAtMillis != 1_000 || ev.DeviceReleasedAtMillis != 1_500 ||
		ev.LeaseID != "lease-pending" || ev.PodUID != "uid-pending" ||
		ev.CardID != "card-a" || ev.Node != "node-a" || ev.DeviceID != "node-a/gpu-0" {
		t.Fatalf("bound pending evidence = %+v", ev)
	}

	legacy := testLease("lease-legacy-pending", "", model.LeasePending)
	legacyClient := &keyedLeaseClient{status: func(context.Context) ([]model.Lease, error) {
		return []model.Lease{legacy}, nil
	}}
	if err := reconcileOnce(context.Background(), source, legacyClient, agent, 3_000, registry); err != nil {
		t.Fatal(err)
	}
	if len(legacyClient.calls) != 0 {
		t.Fatalf("legacy unbound pending calls = %+v, want none", legacyClient.calls)
	}
}

func TestReconcileOnceOwnerStrictDefersEvidenceBoundTerminalActions(t *testing.T) {
	agent, err := leaseagent.New(leaseagent.Policy{
		RequireTerminalEvidence: true,
		DeferTerminalEvidence:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	active := testLease("lease-active", "uid-active", model.LeaseActive)
	pending := testLease("lease-pending", "uid-pending", model.LeasePending)
	source := &staticPodSource{}
	source.set(
		leaseagent.PodObservation{UID: "uid-active", Phase: leaseagent.PodSucceeded},
		leaseagent.PodObservation{UID: "uid-pending", Phase: leaseagent.PodFailed},
	)
	client := &keyedLeaseClient{status: func(context.Context) ([]model.Lease, error) {
		return []model.Lease{active, pending}, nil
	}}
	registry := metrics.New()
	if err := reconcileOnce(context.Background(), source, client, agent, 1_000, registry); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("deferred owner reconcile calls = %+v, want none", client.calls)
	}
	if text := leaseMetricsText(t, registry); strings.Contains(text, "lease_controller_evidence_blocked_total") {
		t.Fatalf("deferred owner reported evidence block:\n%s", text)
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
