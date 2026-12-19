package driver

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	resourceapi "k8s.io/api/resource/v1"
)

func TestBindClaimLeasesRetriesWithNewAttemptAfterRollback(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("claim-uid-1", driverResult("gpu-0")), nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	server.SetLeaseClient(leases, "")
	prepared := []PreparedDevice{{PoolName: testNode, DeviceName: "gpu-0", RequestName: "gpu", Generation: 1}}
	ctx := context.Background()
	first, err := server.bindClaimLeases(ctx, "claim-uid-1", "pod-uid-1", prepared, true)
	if err != nil {
		t.Fatalf("first bind: %v", err)
	}
	firstRef := first[deviceKey(testNode, "gpu-0")]
	if firstRef.LeaseID == "" {
		t.Fatal("first bind returned no lease id")
	}
	if got := leases.leases[firstRef.LeaseID]; got.Source != "dra" || got.DeviceID != "node-a/gpu-0" {
		t.Fatalf("first lease metadata = %+v", got)
	}
	// Simulate rollback of the first prepare after lease activation.
	server.abortBoundLeases(ctx, "claim-uid-1", first)
	if got := leases.leases[firstRef.LeaseID].State; got != model.LeaseFailed {
		t.Fatalf("rollback lease state = %s, want failed", got)
	}
	second, err := server.bindClaimLeases(ctx, "claim-uid-1", "pod-uid-1", prepared, true)
	if err != nil {
		t.Fatalf("retry bind after rollback: %v", err)
	}
	secondRef := second[deviceKey(testNode, "gpu-0")]
	if secondRef.LeaseID == "" || secondRef.LeaseID == firstRef.LeaseID {
		t.Fatalf("retry lease = %+v, first = %+v", secondRef, firstRef)
	}
	if got := leases.leases[secondRef.LeaseID]; got.State != model.LeaseActive {
		t.Fatalf("retry lease state = %+v", got)
	}
}

func TestRecoverRejectsTerminalLeaseForPreparedClaim(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := state.Add(StateEntry{
		ClaimUID: "claim-uid-1", PodUID: "pod-uid-1", Pool: testNode, Device: "gpu-0", Generation: 1, LeaseID: "lease-dead",
	}); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("claim-uid-1", driverResult("gpu-0")), nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-dead"] = model.Lease{ID: "lease-dead", State: model.LeaseReleased, Source: "dra"}
	server.SetLeaseClient(leases, "")
	err = server.Recover()
	if err == nil || !strings.Contains(err.Error(), "live lease") {
		t.Fatalf("Recover error = %v, want terminal lease refusal", err)
	}
	if entries, loadErr := state.Load(); loadErr != nil || len(entries) != 1 {
		t.Fatalf("Recover dropped prepared state: entries=%+v err=%v", entries, loadErr)
	}
}

func TestBindClaimLeasesReusesRecordedLiveLeaseOnRetry(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("claim-uid-1", driverResult("gpu-0")), nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	server.SetLeaseClient(leases, "")
	prepared := []PreparedDevice{{PoolName: testNode, DeviceName: "gpu-0", RequestName: "gpu", Generation: 1}}
	ctx := context.Background()
	first, err := server.bindClaimLeases(ctx, "claim-uid-1", "pod-uid-1", prepared, true)
	if err != nil {
		t.Fatal(err)
	}
	ref := first[deviceKey(testNode, "gpu-0")]
	if err := state.Add(StateEntry{ClaimUID: "claim-uid-1", PodUID: "pod-uid-1", Pool: testNode, Device: "gpu-0", Generation: 1, LeaseID: ref.LeaseID}); err != nil {
		t.Fatal(err)
	}
	// Recreate the server to model a restart: claimLeases is empty, state holds
	// the live lease. A non-fresh prepare must reuse it, not reserve a new one.
	restarted, err := NewServer(testDriver, testNode, allocator, writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("claim-uid-1", driverResult("gpu-0")), nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetLeaseClient(leases, "")
	second, err := restarted.bindClaimLeases(ctx, "claim-uid-1", "pod-uid-1", prepared, false)
	if err != nil {
		t.Fatalf("retry bind: %v", err)
	}
	if got := second[deviceKey(testNode, "gpu-0")].LeaseID; got != ref.LeaseID {
		t.Fatalf("retry lease = %q, want reused %q", got, ref.LeaseID)
	}
	if len(leases.leases) != 1 {
		t.Fatalf("retry created duplicate lease: %+v", leases.leases)
	}
	_ = server
	_ = writer
}

func TestRefreshProtectorSkipsLiveLeasedDevice(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-live"] = model.Lease{
		ID: "lease-live", Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
		State: model.LeaseActive, DeviceID: testNode + "/gpu-0",
	}
	server.SetLeaseClient(leases, "")
	server.refreshProtector(context.Background())
	claim, err := allocator.Allocate(dra.Claim{UID: "unpinned", PodUID: "pod-unpinned", Node: testNode, Slices: 1, MemoryMiB: 8192}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if claim.DeviceID == "gpu-0" {
		t.Fatalf("allocator chose leased device: %+v", claim)
	}
}
