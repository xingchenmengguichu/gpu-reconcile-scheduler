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
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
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
	first, err := server.bindClaimLeases(ctx, "claim-uid-1", "default/claim-1", "", "pod-uid-1", prepared, true)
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
	second, err := server.bindClaimLeases(ctx, "claim-uid-1", "default/claim-1", "", "pod-uid-1", prepared, true)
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
	if err := server.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if entries, loadErr := state.Load(); loadErr != nil || len(entries) != 0 {
		t.Fatalf("Recover kept invalid claim active: entries=%+v err=%v", entries, loadErr)
	}
	if quarantined, loadErr := state.LoadQuarantined(); loadErr != nil || len(quarantined) != 1 || quarantined[0].ClaimUID != "claim-uid-1" {
		t.Fatalf("Recover quarantine = %+v err=%v", quarantined, loadErr)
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
	first, err := server.bindClaimLeases(ctx, "claim-uid-1", "default/claim-1", "", "pod-uid-1", prepared, true)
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
	second, err := restarted.bindClaimLeases(ctx, "claim-uid-1", "default/claim-1", "", "pod-uid-1", prepared, false)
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

func TestPrepareAdoptsPreallocatedPlacementLease(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	claim := allocatedClaim("claim-uid-pre", driverResult("gpu-0"))
	claim.Name = "claim-pre"
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-pre"}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return claim, nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-pre"] = model.Lease{
		ID: "lease-pre", PodID: "pod-1", PodUID: "pod-uid-1",
		Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
		State:     model.LeasePending, DeviceID: testNode + "/gpu-0", ClaimID: "default/claim-pre",
		AllocationID: "alloc-pre", ClaimUID: "claim-uid-pre",
		Source: "placement", Slices: 1, MemoryMiB: 8192, StartMillis: 1000, LastActiveMillis: 1000,
	}
	server.SetLeaseClient(leases, "")
	ctx := context.Background()
	resp, err := server.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-pre", Uid: "claim-uid-pre"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared := resp.Claims["claim-uid-pre"]
	if prepared == nil || prepared.Error != "" {
		t.Fatalf("prepare = %+v, want success", prepared)
	}
	entries, err := state.Load()
	if err != nil || len(entries) != 1 || entries[0].LeaseID != "lease-pre" {
		t.Fatalf("state entries=%+v err=%v, want adopted lease-pre", entries, err)
	}
	if len(leases.leases) != 1 || leases.leases["lease-pre"].State != model.LeaseActive ||
		leases.leases["lease-pre"].Source != "placement" {
		t.Fatalf("preallocated lease was not activated/adopted: %+v", leases.leases)
	}
	unprepare, err := server.NodeUnprepareResources(ctx, &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-pre", Uid: "claim-uid-pre"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if unprepare.Claims["claim-uid-pre"].Error != "" {
		t.Fatalf("unprepare error = %s", unprepare.Claims["claim-uid-pre"].Error)
	}
	if leases.leases["lease-pre"].State != model.LeaseReleased {
		t.Fatalf("unprepare lease state = %s, want released", leases.leases["lease-pre"].State)
	}
}

func TestPrepareAdoptsActiveMultiCardSelectionLease(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	claim := allocatedClaim("claim-uid-multi", driverResult("gpu-0"))
	claim.Name = "claim-multi"
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-multi"}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return claim, nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-multi"] = model.Lease{
		ID: "lease-multi", PodID: "pod-1", PodUID: "pod-uid-1",
		Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
		State:     model.LeaseActive, DeviceID: testNode + "/gpu-0", ClaimID: "default/claim-multi",
		AllocationID: "alloc-multi", ClaimUID: "claim-uid-multi",
		Source: model.LeaseSourceMultiCardDRA, Slices: 1, MemoryMiB: 8192,
		StartMillis: 1000, ActivationMillis: 1000, LastActiveMillis: 1000,
	}
	server.SetLeaseClient(leases, "")
	ctx := context.Background()
	resp, err := server.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-multi", Uid: "claim-uid-multi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared := resp.Claims["claim-uid-multi"]
	if prepared == nil || prepared.Error != "" {
		t.Fatalf("prepare = %+v, want success", prepared)
	}
	entries, err := state.Load()
	if err != nil || len(entries) != 1 || entries[0].LeaseID != "lease-multi" {
		t.Fatalf("state entries=%+v err=%v, want adopted lease-multi", entries, err)
	}
	if got := leases.leases["lease-multi"]; got.State != model.LeaseActive || got.Source != model.LeaseSourceMultiCardDRA {
		t.Fatalf("multi-card lease was not adopted: %+v", got)
	}
}

func TestPrepareIgnoresTerminalLeaseFromOlderClaimUID(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	claim := allocatedClaim("claim-uid-new", driverResult("gpu-0"))
	claim.Name = "claim-reused"
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-new"}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return claim, nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-old"] = model.Lease{
		ID: "lease-old", PodID: "pod-old", PodUID: "pod-uid-old",
		Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
		State:     model.LeaseReleased, DeviceID: testNode + "/gpu-0", ClaimID: "default/claim-reused",
		AllocationID: "alloc-old", ClaimUID: "claim-uid-old", Source: "placement",
		StartMillis: 1000, LastActiveMillis: 1000, EndMillis: 1500,
	}
	leases.leases["lease-new"] = model.Lease{
		ID: "lease-new", PodID: "pod-1", PodUID: "pod-uid-1",
		Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
		State:     model.LeasePending, DeviceID: testNode + "/gpu-0", ClaimID: "default/claim-reused",
		AllocationID: "alloc-new", ClaimUID: "claim-uid-new", Source: "placement",
		Slices: 1, MemoryMiB: 8192, StartMillis: 2000, LastActiveMillis: 2000,
	}
	server.SetLeaseClient(leases, "")
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-reused", Uid: "claim-uid-new"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared := resp.Claims["claim-uid-new"]; prepared == nil || prepared.Error != "" {
		t.Fatalf("prepare = %+v, want success with new lease", prepared)
	}
	if leases.leases["lease-new"].State != model.LeaseActive {
		t.Fatalf("new lease was not adopted: %+v", leases.leases["lease-new"])
	}
	entries, err := state.Load()
	if err != nil || len(entries) != 1 || entries[0].LeaseID != "lease-new" {
		t.Fatalf("state = %+v err=%v, want lease-new", entries, err)
	}
}

func TestPrepareRejectsUnboundPreallocatedLease(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-unbound", driverResult("gpu-0"))
	claim.Name = "claim-unbound"
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-unbound"}
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return claim, nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-unbound"] = model.Lease{
		ID: "lease-unbound", PodID: "pod-1",
		Placement: model.Placement{Node: testNode, CardID: "gpu-0"},
		State:     model.LeasePending, DeviceID: testNode + "/gpu-0", ClaimID: "default/claim-unbound",
		AllocationID: "alloc-unbound", Source: "placement",
		Slices: 1, MemoryMiB: 8192, StartMillis: 1000, LastActiveMillis: 1000,
	}
	server.SetLeaseClient(leases, "")
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-unbound", Uid: "claim-uid-unbound"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared := resp.Claims["claim-uid-unbound"]; prepared == nil || !strings.Contains(prepared.Error, "not bound") {
		t.Fatalf("prepare = %+v, want unbound refusal", prepared)
	}
	if leases.leases["lease-unbound"].State != model.LeasePending {
		t.Fatalf("unbound lease changed state: %+v", leases.leases["lease-unbound"])
	}
}

func TestQuarantinedClaimBlocksDeviceAfterRecovery(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := state.Add(StateEntry{
		ClaimUID: "claim-quarantine", PodUID: "pod-quarantine", Pool: testNode, Device: "gpu-9", Generation: 1,
	}); err != nil {
		t.Fatal(err)
	}
	claim := allocatedClaim("claim-quarantine", driverResult("gpu-0"))
	server, err := NewServer(testDriver, testNode, allocator, writer, state, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return claim, nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-quarantine", Uid: "claim-quarantine"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared := resp.Claims["claim-quarantine"]; prepared == nil || !strings.Contains(prepared.Error, "quarantined") {
		t.Fatalf("prepare = %+v, want quarantine refusal", prepared)
	}
	if len(allocator.Claims()) != 0 {
		t.Fatalf("quarantined claim allocated device: %+v", allocator.Claims())
	}
}

func TestPrepareRejectsMismatchedPreallocatedLease(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-pre", driverResult("gpu-0"))
	claim.Name = "claim-pre"
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-pre"}
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return claim, nil
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	leases := newFakeLeaseClient()
	leases.leases["lease-pre"] = model.Lease{
		ID: "lease-pre", PodID: "pod-1", PodUID: "pod-uid-1",
		Placement: model.Placement{Node: testNode, CardID: "gpu-1"},
		State:     model.LeasePending, DeviceID: testNode + "/gpu-1", ClaimID: "default/claim-pre",
		AllocationID: "alloc-pre", ClaimUID: "claim-uid-pre",
		Source: "placement", Slices: 1, MemoryMiB: 8192, StartMillis: 1000, LastActiveMillis: 1000,
	}
	server.SetLeaseClient(leases, "")
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-pre", Uid: "claim-uid-pre"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared := resp.Claims["claim-uid-pre"]; prepared == nil || !strings.Contains(prepared.Error, "does not match allocated device") {
		t.Fatalf("prepare = %+v, want preallocation mismatch", prepared)
	}
	if leases.leases["lease-pre"].State != model.LeasePending {
		t.Fatalf("mismatch changed preallocated lease: %+v", leases.leases["lease-pre"])
	}
	for _, claim := range allocator.Claims() {
		if claim.State == dra.ClaimAllocated {
			t.Fatalf("mismatch leaked allocated device: %+v", claim)
		}
	}
	if len(leases.leases) != 1 {
		t.Fatalf("mismatch changed lease count: %+v", leases.leases)
	}
}
