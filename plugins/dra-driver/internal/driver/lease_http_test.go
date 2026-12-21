package driver

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	admissionclient "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission/client"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	resourceapi "k8s.io/api/resource/v1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

type driverTestCards []model.Card

func (s driverTestCards) Cards(int64) ([]model.Card, error) {
	return append([]model.Card(nil), s...), nil
}

func TestPrepareAndUnprepareAgainstRealAdmissionHTTP(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{Disabled: true},
		Cards: driverTestCards{
			{ID: "gpu-0", Node: testNode, SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			{ID: "gpu-1", Node: testNode, SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
		Devices: admission.StaticDeviceSource{
			{PoolID: testNode, DeviceID: "gpu-0", CardID: "gpu-0"},
			{PoolID: testNode, DeviceID: "gpu-1", CardID: "gpu-1"},
		},
		Now: func() int64 { return 1_000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler.Mux())
	defer httpServer.Close()
	client, err := admissionclient.New(httpServer.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-http", driverResult("gpu-1"))
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-http"}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) { return claim, nil }
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	server.SetLeaseClient(client, "")
	ctx := context.Background()
	reserved, err := client.Reserve(ctx, admission.AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-1", PodUID: "pod-uid-1", Slices: 1, MemoryMiB: 8192},
		Node: testNode, CardID: "gpu-1", DeviceID: testNode + "/gpu-1",
		ClaimID: "default/claim-1", AllocationID: "alloc-http", Source: "placement",
		RequestID: "reserve-http",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, ClaimID: "default/claim-1", ClaimUID: "claim-uid-http", RequestID: "bind-claim-http",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: "pod-uid-1", RequestID: "bind-pod-http",
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := server.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-http"}},
	})
	if err != nil || resp.Claims["claim-uid-http"].Error != "" {
		t.Fatalf("prepare resp=%+v err=%v", resp, err)
	}
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].State != model.LeaseActive ||
		leases[0].DeviceID != testNode+"/gpu-1" || leases[0].PodUID != "pod-uid-1" {
		t.Fatalf("leases after prepare = %+v", leases)
	}
	unprepare, err := server.NodeUnprepareResources(ctx, &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-http"}},
	})
	if err != nil || unprepare.Claims["claim-uid-http"].Error != "" {
		t.Fatalf("unprepare resp=%+v err=%v", unprepare, err)
	}
	leases, err = client.StatusLeases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].State != model.LeaseReleased {
		t.Fatalf("leases after unprepare = %+v", leases)
	}
}

func TestStrictUnprepareAgainstRealAdmissionHTTP(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{Disabled: true},
		Cards: driverTestCards{
			{ID: "gpu-0", Node: testNode, SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
			{ID: "gpu-1", Node: testNode, SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
		Devices: admission.StaticDeviceSource{
			{PoolID: testNode, DeviceID: "gpu-0", CardID: "gpu-0"},
			{PoolID: testNode, DeviceID: "gpu-1", CardID: "gpu-1"},
		},
		RequireTerminalEvidence: true,
		Now:                     func() int64 { return time.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler.Mux())
	defer httpServer.Close()
	client, err := admissionclient.New(httpServer.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-strict", driverResult("gpu-1"))
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-strict"}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) { return claim, nil }
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	server.SetLeaseClient(client, "")
	server.SetRequireTerminalEvidence(true)
	ctx := context.Background()
	reserved, err := client.Reserve(ctx, admission.AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-1", PodUID: "pod-uid-1", Slices: 1, MemoryMiB: 8192},
		Node: testNode, CardID: "gpu-1", DeviceID: testNode + "/gpu-1",
		ClaimID: "default/claim-1", AllocationID: "alloc-strict", Source: "placement",
		RequestID: "reserve-strict",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, ClaimID: "default/claim-1", ClaimUID: "claim-uid-strict", RequestID: "bind-claim-strict",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: "pod-uid-1", RequestID: "bind-pod-strict",
	}); err != nil {
		t.Fatal(err)
	}
	prep, err := server.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-strict"}},
	})
	if err != nil || prep.Claims["claim-uid-strict"].Error != "" {
		t.Fatalf("prepare resp=%+v err=%v", prep, err)
	}
	unprep, err := server.NodeUnprepareResources(ctx, &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-strict"}},
	})
	if err != nil || unprep.Claims["claim-uid-strict"].Error != "" {
		t.Fatalf("strict unprepare resp=%+v err=%v", unprep, err)
	}
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].State != model.LeaseReleased {
		t.Fatalf("leases after strict unprepare = %+v", leases)
	}
}

func TestLegacyUnprepareRejectedByStrictAdmissionHTTP(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store: store,
		Gate:  reconcile.Gate{Disabled: true},
		Cards: driverTestCards{
			{ID: "gpu-1", Node: testNode, SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
		Devices: admission.StaticDeviceSource{
			{PoolID: testNode, DeviceID: "gpu-1", CardID: "gpu-1"},
		},
		RequireTerminalEvidence: true,
		Now:                     func() int64 { return time.Now().UnixMilli() },
	})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler.Mux())
	defer httpServer.Close()
	client, err := admissionclient.New(httpServer.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	claim := allocatedClaim("claim-uid-legacy", driverResult("gpu-1"))
	claim.Annotations = map[string]string{annotationAllocationID: "alloc-legacy"}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) { return claim, nil }
	state := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	server, err := NewServer(testDriver, testNode, allocator, writer, state, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	server.SetLeaseClient(client, "")
	ctx := context.Background()
	reserved, err := client.Reserve(ctx, admission.AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-1", PodUID: "pod-uid-1", Slices: 1, MemoryMiB: 8192},
		Node: testNode, CardID: "gpu-1", DeviceID: testNode + "/gpu-1",
		ClaimID: "default/claim-1", AllocationID: "alloc-legacy", Source: "placement",
		RequestID: "reserve-legacy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, ClaimID: "default/claim-1", ClaimUID: "claim-uid-legacy", RequestID: "bind-claim-legacy",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.BindWithRequestID(ctx, admission.BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: "pod-uid-1", RequestID: "bind-pod-legacy",
	}); err != nil {
		t.Fatal(err)
	}
	prep, err := server.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-legacy"}},
	})
	if err != nil || prep.Claims["claim-uid-legacy"].Error != "" {
		t.Fatalf("prepare resp=%+v err=%v", prep, err)
	}
	unprep, err := server.NodeUnprepareResources(ctx, &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-legacy"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if unprep.Claims["claim-uid-legacy"].Error == "" {
		t.Fatal("legacy unprepare succeeded against strict admission without evidence")
	}
	leases, err := client.StatusLeases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].State != model.LeaseActive {
		t.Fatalf("lease after rejected legacy unprepare = %+v", leases)
	}
}
