package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/leaseagent"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

const multiCardBaselineJSON = `{"cards":{` +
	`"node-a/card-0":{"used_mib":0,"used_slices":0,"uuid":"GPU-a","pci_address":"0000:01:00.0"},` +
	`"node-a/card-1":{"used_mib":0,"used_slices":0,"uuid":"GPU-b","pci_address":"0000:02:00.0"}}}`

func overwriteMultiCardTelemetrySnapshot(t *testing.T, path string, sampledAtMillis int64, cards ...telemetry.Card) {
	t.Helper()
	data, err := json.Marshal(telemetry.Snapshot{
		SampledAtMillis: sampledAtMillis,
		Cards:           cards,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func multiCardLiveLeases() (model.Lease, model.Lease) {
	first := observerLiveLease("lease-a", "uid-a", model.LeaseActive)
	first.Placement = model.Placement{Node: "node-a", CardID: "node-a/card-0"}
	second := observerLiveLease("lease-b", "uid-b", model.LeaseActive)
	second.Placement = model.Placement{Node: "node-a", CardID: "node-a/card-1"}
	return first, second
}

func TestObserverMultipleCardsReleaseIndependently(t *testing.T) {
	baselinePath := writeDeviceReleaseBaselineFile(t, multiCardBaselineJSON)
	snapshotPath := filepath.Join(t.TempDir(), "telemetry.json")
	overwriteMultiCardTelemetrySnapshot(t, snapshotPath, 1000,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1000),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 256, 0, 1000),
	)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: snapshotPath, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 10000, BaselineFile: baselinePath,
	}
	first, second := multiCardLiveLeases()
	live := &fakeLiveLeaseReader{}
	live.set(first, second)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	registry := metrics.New()
	observer := newObserverReconciler(client, live, source, agent, registry)
	pods := []leaseagent.PodObservation{
		observerPod("uid-a", "lease-a", "node-a/card-0", "node-a", leaseagent.PodSucceeded),
		observerPod("uid-b", "lease-b", "node-a/card-1", "node-a", leaseagent.PodSucceeded),
	}

	if err := observer.Reconcile(context.Background(), pods, 1000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].Kind != leaseagent.ActionComplete ||
		client.calls[0].LeaseID != "lease-a" {
		t.Fatalf("first multi-card pass calls = %+v, want complete for lease-a only", client.calls)
	}
	evidence := client.calls[0].Evidence
	if evidence == nil || evidence.LeaseID != "lease-a" || evidence.PodUID != "uid-a" ||
		evidence.CardID != "node-a/card-0" || evidence.Node != "node-a" ||
		evidence.PodGoneAtMillis != 1000 || evidence.DeviceReleasedAtMillis != 1000 {
		t.Fatalf("lease-a evidence = %+v", evidence)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, `reason="device_release_unconfirmed"`) {
		t.Fatalf("metrics missing blocked card release:\n%s", text)
	}

	overwriteMultiCardTelemetrySnapshot(t, snapshotPath, 1100,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1100),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1100),
	)
	if err := observer.Reconcile(context.Background(), pods, 1100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 2 || client.calls[1].Kind != leaseagent.ActionComplete ||
		client.calls[1].LeaseID != "lease-b" || client.calls[1].Evidence == nil ||
		client.calls[1].Evidence.CardID != "node-a/card-1" ||
		client.calls[1].Evidence.DeviceReleasedAtMillis != 1100 {
		t.Fatalf("second multi-card pass calls = %+v, want complete for lease-b", client.calls)
	}
}

func TestObserverMultiCardBaselineIdentityMismatchBlocksOnlyThatCard(t *testing.T) {
	baselinePath := writeDeviceReleaseBaselineFile(t, multiCardBaselineJSON)
	snapshotPath := filepath.Join(t.TempDir(), "telemetry.json")
	overwriteMultiCardTelemetrySnapshot(t, snapshotPath, 1000,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1000),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-wrong", "0000:02:00.0", 0, 0, 1000),
	)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: snapshotPath, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 10000, BaselineFile: baselinePath,
	}
	first, second := multiCardLiveLeases()
	live := &fakeLiveLeaseReader{}
	live.set(first, second)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, source, agent, nil)
	pods := []leaseagent.PodObservation{
		observerPod("uid-a", "lease-a", "node-a/card-0", "node-a", leaseagent.PodSucceeded),
		observerPod("uid-b", "lease-b", "node-a/card-1", "node-a", leaseagent.PodSucceeded),
	}

	if err := observer.Reconcile(context.Background(), pods, 1000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].LeaseID != "lease-a" {
		t.Fatalf("identity mismatch calls = %+v, want only lease-a complete", client.calls)
	}

	overwriteMultiCardTelemetrySnapshot(t, snapshotPath, 1100,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1100),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1100),
	)
	if err := observer.Reconcile(context.Background(), pods, 1100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 2 || client.calls[1].LeaseID != "lease-b" {
		t.Fatalf("restored identity calls = %+v, want lease-b complete", client.calls)
	}
}

func TestObserverMultiCardHydrationAfterRestart(t *testing.T) {
	baselinePath := writeDeviceReleaseBaselineFile(t, multiCardBaselineJSON)
	snapshotPath := filepath.Join(t.TempDir(), "telemetry.json")
	overwriteMultiCardTelemetrySnapshot(t, snapshotPath, 1900,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1900),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1900),
	)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: snapshotPath, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 10000, BaselineFile: baselinePath,
	}
	first, second := multiCardLiveLeases()
	live := &fakeLiveLeaseReader{}
	live.set(first, second)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, source, agent, nil)

	if err := observer.Reconcile(context.Background(), nil, 2000); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("restart first pass calls = %+v, want none during grace", client.calls)
	}
	if err := observer.Reconcile(context.Background(), nil, 2100); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("restart with release sample before pod-gone calls = %+v, want none", client.calls)
	}

	overwriteMultiCardTelemetrySnapshot(t, snapshotPath, 2050,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 2050),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 2050),
	)
	if err := observer.Reconcile(context.Background(), nil, 2200); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 2 {
		t.Fatalf("restart recovery calls = %+v, want two aborts", client.calls)
	}
	for _, call := range client.calls {
		if call.Kind != leaseagent.ActionAbort || call.Evidence == nil ||
			call.Evidence.PodGoneAtMillis != 2000 || call.Evidence.DeviceReleasedAtMillis != 2050 {
			t.Fatalf("restart recovery call = %+v, want abort with pod-gone 2000 and release 2050", call)
		}
	}
}

func TestObserverRunningMultiCardLeasesAreNotTimerReclaimed(t *testing.T) {
	baselinePath := writeDeviceReleaseBaselineFile(t, multiCardBaselineJSON)
	snapshotPath := writeMultiCardTelemetrySnapshot(t, 1000,
		multiCardSnapshotCard("node-a/card-0", "node-a", "GPU-a", "0000:01:00.0", 0, 0, 1000),
		multiCardSnapshotCard("node-a/card-1", "node-a", "GPU-b", "0000:02:00.0", 0, 0, 1000),
	)
	source := telemetrySnapshotDeviceReleaseSource{
		Path: snapshotPath, DeclaredSource: model.DeclaredSourceStaticCapacity,
		MaxAgeMillis: 10000, BaselineFile: baselinePath,
	}
	first, second := multiCardLiveLeases()
	live := &fakeLiveLeaseReader{}
	live.set(first, second)
	agent := observerAgent(t, leaseagent.Policy{MissingGraceMillis: 100, HeartbeatIntervalMillis: 500})
	client := &keyedLeaseClient{}
	observer := newObserverReconciler(client, live, source, agent, nil)
	pods := []leaseagent.PodObservation{
		observerPod("uid-a", "lease-a", "node-a/card-0", "node-a", leaseagent.PodRunning),
		observerPod("uid-b", "lease-b", "node-a/card-1", "node-a", leaseagent.PodRunning),
	}

	for _, now := range []int64{1000, 3000, 5000} {
		if err := observer.Reconcile(context.Background(), pods, now); err != nil {
			t.Fatal(err)
		}
		if len(client.calls) != 0 {
			t.Fatalf("running multi-card leases at %d calls = %+v, want none", now, client.calls)
		}
	}
}
