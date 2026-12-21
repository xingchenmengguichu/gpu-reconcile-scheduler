package driver

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
	registerapi "k8s.io/kubelet/pkg/apis/pluginregistration/v1"
)

const (
	testDriver = "dra.gpu-reconcile.io"
	testNode   = "node-a"
)

// testAllocator seeds one pool with two synthetic devices.
func testAllocator(t *testing.T) *dra.Allocator {
	t.Helper()
	return testAllocatorAt(t, 1)
}

// testAllocatorAt seeds the same pool at a chosen generation.
func testAllocatorAt(t *testing.T, generation int64) *dra.Allocator {
	t.Helper()
	allocator, err := dra.New([]dra.Pool{{
		ID:         testNode,
		Node:       testNode,
		Generation: generation,
		Devices: []dra.Device{
			{ID: "gpu-0", Healthy: true, Card: model.Card{ID: "gpu-0", Node: testNode, MemoryMiB: 8192, SliceCount: 1}},
			{ID: "gpu-1", Healthy: true, Card: model.Card{ID: "gpu-1", Node: testNode, MemoryMiB: 8192, SliceCount: 1}},
		},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return allocator
}

// allocatedClaim builds a claim whose allocation names this driver's devices.
func allocatedClaim(uid string, results ...resourceapi.DeviceRequestAllocationResult) *resourceapi.ResourceClaim {
	return &resourceapi.ResourceClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "claim-1", UID: types.UID(uid)},
		Status: resourceapi.ResourceClaimStatus{
			ReservedFor: []resourceapi.ResourceClaimConsumerReference{{Resource: "pods", Name: "pod-1", UID: types.UID("pod-uid-1")}},
			Allocation: &resourceapi.AllocationResult{
				Devices: resourceapi.DeviceAllocationResult{Results: results},
			},
		},
	}
}

func driverResult(device string) resourceapi.DeviceRequestAllocationResult {
	return resourceapi.DeviceRequestAllocationResult{
		Request: "gpu",
		Driver:  testDriver,
		Pool:    testNode,
		Device:  device,
	}
}

func newTestServer(t *testing.T, allocator *dra.Allocator, claim *resourceapi.ResourceClaim, getErr error) (*Server, *CDIWriter) {
	t.Helper()
	dir := t.TempDir()
	writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		if getErr != nil {
			return nil, getErr
		}
		if claim == nil {
			return nil, errors.New("no claim configured")
		}
		return claim, nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return server, writer
}

func TestPreparePreparesAllocatedDevices(t *testing.T) {
	allocator := testAllocator(t)
	server, writer := newTestServer(t, allocator, allocatedClaim("claim-uid-1", driverResult("gpu-1")), nil)
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared := resp.Claims["claim-uid-1"]
	if prepared == nil || prepared.Error != "" {
		t.Fatalf("prepare = %+v, want no error", prepared)
	}
	if len(prepared.Devices) != 1 {
		t.Fatalf("devices = %d, want 1", len(prepared.Devices))
	}
	device := prepared.Devices[0]
	if device.PoolName != testNode || device.DeviceName != "gpu-1" || device.RequestNames[0] != "gpu" {
		t.Fatalf("device = %+v", device)
	}
	if device.CdiDeviceIds[0] != testDriver+"/gpu=gpu-1" {
		t.Fatalf("CDI ID = %s", device.CdiDeviceIds[0])
	}
	// The spec file exists and names the mounted device.
	data, err := os.ReadFile(writer.specPath("claim-uid-1"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"kind: " + testDriver + "/gpu", "name: gpu-1", "GPU_RECONCILE_FAKE_DEVICE=gpu-1", "GPU_RECONCILE_CLAIM=claim-uid-1", "path: /dev/gpu-reconcile-fake-gpu-1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("spec file misses %q:\n%s", want, text)
		}
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate: %v", violations)
	}
}

func TestPrepareIsIdempotent(t *testing.T) {
	allocator := testAllocator(t)
	server, _ := newTestServer(t, allocator, allocatedClaim("claim-uid-1", driverResult("gpu-0")), nil)
	req := &drapb.NodePrepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "claim-uid-1"}}}
	first, err := server.NodePrepareResources(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := server.NodePrepareResources(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Claims["claim-uid-1"].Devices[0].DeviceName != second.Claims["claim-uid-1"].Devices[0].DeviceName {
		t.Fatal("prepare is not idempotent")
	}
	if len(allocator.Claims()) != 1 {
		t.Fatalf("claims = %d, want 1", len(allocator.Claims()))
	}
}

func TestPrepareRejectsBadRequests(t *testing.T) {
	cases := []struct {
		name      string
		allocator func(t *testing.T) *dra.Allocator
		claim     *resourceapi.ResourceClaim
		uid       string
	}{
		{
			name:      "unallocated claim",
			allocator: testAllocator,
			claim:     &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "claim-1", UID: "uid-1"}},
			uid:       "uid-1",
		},
		{
			name:      "other driver's devices",
			allocator: testAllocator,
			claim: &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "claim-1", UID: "uid-1"}, Status: resourceapi.ResourceClaimStatus{
				Allocation: &resourceapi.AllocationResult{Devices: resourceapi.DeviceAllocationResult{Results: []resourceapi.DeviceRequestAllocationResult{{
					Request: "gpu", Driver: "other.example.com", Pool: "pool", Device: "d",
				}}}},
			}},
			uid: "uid-1",
		},
		{
			name:      "unknown device",
			allocator: testAllocator,
			claim:     allocatedClaim("uid-1", driverResult("gpu-9")),
			uid:       "uid-1",
		},
	}
	for _, testCase := range cases {
		allocator := testCase.allocator(t)
		server, _ := newTestServer(t, allocator, testCase.claim, nil)
		resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
			Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: testCase.uid}},
		})
		if err != nil {
			t.Fatalf("%s: %v", testCase.name, err)
		}
		if got := resp.Claims[testCase.uid]; got == nil || got.Error == "" {
			t.Fatalf("%s: expected an error response, got %+v", testCase.name, got)
		}
	}
}

func TestPrepareRejectsUIDMismatchAndFetchFailure(t *testing.T) {
	allocator := testAllocator(t)
	server, _ := newTestServer(t, allocator, allocatedClaim("uid-1", driverResult("gpu-0")), nil)
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-2"].Error == "" {
		t.Fatal("expected a UID mismatch error")
	}
	allocator2 := testAllocator(t)
	server2, _ := newTestServer(t, allocator2, nil, errors.New("api server down"))
	resp2, err := server2.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp2.Claims["uid-1"].Error == "" {
		t.Fatal("expected a fetch error")
	}
}

func TestPrepareRejectsTakenDevice(t *testing.T) {
	allocator := testAllocator(t)
	server, _ := newTestServer(t, allocator, allocatedClaim("uid-1", driverResult("gpu-0")), nil)
	req := &drapb.NodePrepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}}}
	if _, err := server.NodePrepareResources(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	// A second claim pinning the same device must fail while the first holds it.
	second := allocatedClaim("uid-2", driverResult("gpu-0"))
	second.Name = "claim-2"
	server2, _ := newTestServer(t, allocator, second, nil)
	resp, err := server2.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-2", Uid: "uid-2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-2"].Error == "" {
		t.Fatal("expected a double-claim error")
	}
}

func TestUnprepareReleasesAndRemovesSpec(t *testing.T) {
	allocator := testAllocator(t)
	server, writer := newTestServer(t, allocator, allocatedClaim("uid-1", driverResult("gpu-0"), driverResult("gpu-1")), nil)
	if _, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if len(allocator.Claims()) != 2 {
		t.Fatalf("claims = %d, want 2", len(allocator.Claims()))
	}
	if _, err := os.Stat(writer.specPath("uid-1")); err != nil {
		t.Fatalf("spec file missing: %v", err)
	}
	unreq := &drapb.NodeUnprepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}}}
	resp, err := server.NodeUnprepareResources(context.Background(), unreq)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error != "" {
		t.Fatalf("unprepare error: %s", resp.Claims["uid-1"].Error)
	}
	if len(allocator.Claims()) != 2 {
		t.Fatalf("released claims stay recorded, got %d", len(allocator.Claims()))
	}
	for _, claim := range allocator.Claims() {
		if claim.State != dra.ClaimReleased {
			t.Fatalf("claim %s state = %s", claim.UID, claim.State)
		}
	}
	if _, err := os.Stat(writer.specPath("uid-1")); !os.IsNotExist(err) {
		t.Fatalf("spec file still exists: %v", err)
	}
	// Repeating the unprepare is a no-op.
	if _, err := server.NodeUnprepareResources(context.Background(), unreq); err != nil {
		t.Fatal(err)
	}
	// The devices are reusable afterwards.
	if _, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCDIWriter(t *testing.T) {
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	if got := writer.QualifiedName("gpu-0"); got != testDriver+"/gpu=gpu-0" {
		t.Fatalf("qualified name = %s", got)
	}
	// Deterministic file names, independent of characters in the UID.
	firstPath := writer.specPath("a/b")
	if firstPath != writer.specPath("a/b") {
		t.Fatal("spec path is not deterministic")
	}
	if writer.specPath("a/b") == writer.specPath("a/c") {
		t.Fatal("different claims share a spec path")
	}
	if err := writer.Write("uid-1", nil); err == nil {
		t.Fatal("expected an empty-device error")
	}
	// Overwriting an existing spec is atomic and leaves exactly one file.
	first := []PreparedDevice{{PoolName: testNode, DeviceName: "gpu-0", RequestName: "gpu"}}
	second := []PreparedDevice{{PoolName: testNode, DeviceName: "gpu-1", RequestName: "gpu"}}
	if err := writer.Write("uid-1", first); err != nil {
		t.Fatal(err)
	}
	if err := writer.Write("uid-1", second); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(writer.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("dir has %d entries, want 1", len(entries))
	}
	if err := writer.Remove("uid-1"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Remove("uid-1"); err != nil {
		t.Fatalf("remove should be idempotent: %v", err)
	}
}

func TestStateStoreRoundTrip(t *testing.T) {
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	entries, err := store.Load()
	if err != nil || len(entries) != 0 {
		t.Fatalf("missing file should load empty, got %v, %v", entries, err)
	}
	entry := StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}
	if err := store.Add(entry); err != nil {
		t.Fatal(err)
	}
	// Adding the same entry twice does not duplicate it.
	if err := store.Add(entry); err != nil {
		t.Fatal(err)
	}
	entries, err = store.Load()
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v; want one", entries, err)
	}
	// A corrupt file is an error for reads and writes alike: silently
	// rewriting it could free devices that running containers reference.
	// The operator removes the file to start over.
	if err := os.WriteFile(store.Path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("expected a corrupt-file error")
	}
	if err := store.RemoveClaim("uid-1"); err == nil {
		t.Fatal("expected writes on a corrupt file to fail closed")
	}
	_ = os.Remove(store.Path)
	if err := store.Add(entry); err != nil {
		t.Fatal(err)
	}
}

func TestPreparePersistsAndUnprepareDrops(t *testing.T) {
	allocator := testAllocator(t)
	dir := t.TempDir()
	writer := &CDIWriter{Dir: dir, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-1", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Load()
	if err != nil || len(entries) != 1 || entries[0].Device != "gpu-0" || entries[0].Generation != 1 {
		t.Fatalf("state entries = %+v, %v", entries, err)
	}
	if _, err := server.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if entries, err = store.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("state after unprepare = %+v, %v", entries, err)
	}
}

func TestPrepareRollsBackPartialAllocation(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	// gpu-1 is already taken, so the second result fails after gpu-0 was
	// allocated by this prepare.
	if _, err := allocator.Allocate(dra.Claim{
		UID: "other/claim", PodUID: "pod-other", Node: testNode,
		Slices: 1, MemoryMiB: 8192, DeviceID: "gpu-1", PoolID: testNode, Generation: 1,
	}, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-1", driverResult("gpu-0"), driverResult("gpu-1")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error == "" {
		t.Fatal("prepare unexpectedly succeeded")
	}
	claim, ok := allocator.Get("uid-1/gpu-0")
	if ok && claim.State == dra.ClaimAllocated {
		t.Fatal("partial allocation was not rolled back")
	}
	if _, err := os.Stat(writer.specPath("uid-1")); !os.IsNotExist(err) {
		t.Fatalf("partial CDI spec exists: %v", err)
	}
	if entries, err := store.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("state entries = %+v, %v; want none", entries, err)
	}
}

func TestPrepareRollsBackOnCDIWriteFailure(t *testing.T) {
	allocator := testAllocator(t)
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	writer := &CDIWriter{Dir: blocked, DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-1", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error == "" {
		t.Fatal("prepare unexpectedly succeeded")
	}
	pool, _ := allocator.Pool(testNode)
	for _, device := range pool.Devices {
		if device.ID == "gpu-0" && device.ClaimUID != "" {
			t.Fatalf("device gpu-0 still claimed by %q", device.ClaimUID)
		}
	}
	if entries, err := store.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("state entries = %+v, %v; want none", entries, err)
	}
}

func TestPrepareRollsBackOnStateFailure(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := &StateStore{Path: filepath.Join(blocked, "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-1", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error == "" {
		t.Fatal("prepare unexpectedly succeeded")
	}
	pool, _ := allocator.Pool(testNode)
	for _, device := range pool.Devices {
		if device.ID == "gpu-0" && device.ClaimUID != "" {
			t.Fatalf("device gpu-0 still claimed by %q", device.ClaimUID)
		}
	}
	if _, err := os.Stat(writer.specPath("uid-1")); !os.IsNotExist(err) {
		t.Fatalf("CDI spec exists after failed persist: %v", err)
	}
}

func TestPrepareRetryKeepsCommittedSpecOnStateFailure(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-1", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	request := &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	}
	if resp, err := server.NodePrepareResources(context.Background(), request); err != nil || resp.Claims["uid-1"].Error != "" {
		t.Fatalf("first prepare = %+v, %v", resp, err)
	}
	// A retry fails to persist, but the claim and spec from the first prepare
	// are committed and must survive the rollback.
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	server.state = &StateStore{Path: filepath.Join(blocked, "state.json")}
	resp, err := server.NodePrepareResources(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error == "" {
		t.Fatal("retry unexpectedly succeeded")
	}
	if _, err := os.Stat(writer.specPath("uid-1")); err != nil {
		t.Fatalf("committed spec was removed: %v", err)
	}
	if claim, ok := allocator.Get("uid-1/gpu-0"); !ok || claim.State != dra.ClaimAllocated {
		t.Fatalf("claim = %+v, %v; want allocated", claim, ok)
	}
}

func TestUnprepareKeepsClaimWhenCDIRemovalFails(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.Allocate(dra.Claim{
		UID: "uid-1/gpu-0", PodUID: "pod-1", Node: testNode,
		Slices: 1, MemoryMiB: 8192, DeviceID: "gpu-0", PoolID: testNode, Generation: 1,
	}, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory at the spec path makes removal fail.
	if err := os.MkdirAll(writer.specPath("uid-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(writer.specPath("uid-1"), "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := server.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error == "" {
		t.Fatal("unprepare unexpectedly succeeded")
	}
	if claim, ok := allocator.Get("uid-1/gpu-0"); !ok || claim.State != dra.ClaimAllocated {
		t.Fatalf("claim = %+v, %v; want allocated", claim, ok)
	}
}

func TestRecoverQuarantinesUnrecoverableClaimsAndRecoversHealthyClaims(t *testing.T) {
	cases := []struct {
		name     string
		entries  []StateEntry
		wantGood int
		wantQuar int
	}{
		{
			name: "unknown device",
			entries: []StateEntry{
				{ClaimUID: "uid-good", PodUID: "pod-good", Pool: testNode, Device: "gpu-0", Generation: 1},
				{ClaimUID: "uid-unknown", PodUID: "pod-unknown", Pool: testNode, Device: "gpu-9", Generation: 1},
			},
			wantGood: 1, wantQuar: 1,
		},
		{
			name: "stale generation",
			entries: []StateEntry{
				{ClaimUID: "uid-stale", PodUID: "pod-stale", Pool: testNode, Device: "gpu-1", Generation: 7},
			},
			wantGood: 0, wantQuar: 1,
		},
		{
			name: "duplicate device across claims",
			entries: []StateEntry{
				{ClaimUID: "uid-a", PodUID: "pod-a", Pool: testNode, Device: "gpu-0", Generation: 1},
				{ClaimUID: "uid-b", PodUID: "pod-b", Pool: testNode, Device: "gpu-0", Generation: 1},
			},
			wantGood: 0, wantQuar: 2,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			allocator := testAllocator(t)
			writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
			store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
			getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
				return nil, errors.New("not used during recovery")
			}
			server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range testCase.entries {
				if err := store.Add(entry); err != nil {
					t.Fatal(err)
				}
				if err := writer.Write(entry.ClaimUID, []PreparedDevice{{PoolName: testNode, DeviceName: entry.Device, Generation: 1}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := server.Recover(); err != nil {
				t.Fatalf("Recover: %v", err)
			}
			entries, loadErr := store.Load()
			if loadErr != nil || len(entries) != testCase.wantGood {
				t.Fatalf("active state = %+v, err=%v; want %d recoverable entries", entries, loadErr, testCase.wantGood)
			}
			quarantined, quarErr := store.LoadQuarantined()
			if quarErr != nil || len(quarantined) != testCase.wantQuar {
				t.Fatalf("quarantine = %+v, err=%v; want %d", quarantined, quarErr, testCase.wantQuar)
			}
			if testCase.name == "unknown device" {
				if claim, ok := allocator.Get("uid-good/gpu-0"); !ok || claim.State != dra.ClaimAllocated {
					t.Fatalf("healthy claim was not recovered: %+v, %v", claim, ok)
				}
			}
			if violations := allocator.Validate(); len(violations) != 0 {
				t.Fatalf("validate: %v", violations)
			}
		})
	}
}

func TestRecoverQuarantinesActiveGenerationMismatch(t *testing.T) {
	allocator := testAllocatorAt(t, 2)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return nil, errors.New("not used during recovery")
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(StateEntry{ClaimUID: "uid-old", PodUID: "pod-old", Pool: testNode, Device: "gpu-0", Generation: 1}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Write("uid-old", []PreparedDevice{{PoolName: testNode, DeviceName: "gpu-0", Generation: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := server.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if _, ok := allocator.Get("uid-old/gpu-0"); ok {
		t.Fatal("old-generation claim was replayed into the active pool")
	}
	entries, loadErr := store.Load()
	if loadErr != nil || len(entries) != 0 {
		t.Fatalf("active state = %+v, err=%v; want empty", entries, loadErr)
	}
	quarantined, quarErr := store.LoadQuarantined()
	if quarErr != nil || len(quarantined) != 1 || quarantined[0].ClaimUID != "uid-old" {
		t.Fatalf("quarantine = %+v, err=%v; want uid-old", quarantined, quarErr)
	}
	if _, statErr := os.Stat(writer.specPath("uid-old")); !os.IsNotExist(statErr) {
		t.Fatalf("quarantined CDI spec still exists: %v", statErr)
	}
}

func TestPublisherBumpsGenerationOnDeviceChange(t *testing.T) {
	sink := &fakeSink{}
	allocator := testAllocator(t)
	publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Publishing the same set again keeps the generation.
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 1 {
		t.Fatalf("generation = %d, want 1", got)
	}
	// A changed device count is exactly one new generation above the stored
	// one, and the allocator owns that value.
	changed := NewPublisher(testDriver, testNode, 3, 8192, allocator, sink, slog.Default())
	if err := changed.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 2 {
		t.Fatalf("generation after change = %d, want 2", got)
	}
	pool, ok := allocator.Pool(testNode)
	if !ok || pool.Generation != 2 || len(pool.Devices) != 3 {
		t.Fatalf("allocator pool = %+v, %v; want generation 2 with 3 devices", pool, ok)
	}
	if len(sink.slices[SliceName(testDriver, testNode)].Spec.Devices) != 3 {
		t.Fatal("changed device set was not published")
	}
}

type fakeSink struct {
	slices map[string]*resourceapi.ResourceSlice
}

func (s *fakeSink) Ensure(_ context.Context, want *resourceapi.ResourceSlice) error {
	if s.slices == nil {
		s.slices = map[string]*resourceapi.ResourceSlice{}
	}
	s.slices[want.Name] = want.DeepCopy()
	return nil
}

func (s *fakeSink) Current(_ context.Context, name string) (*resourceapi.ResourceSlice, error) {
	if s.slices == nil {
		return nil, nil
	}
	if slice, ok := s.slices[name]; ok {
		return slice.DeepCopy(), nil
	}
	return nil, nil
}

func TestPublisherPublishesAndBumpsGeneration(t *testing.T) {
	sink := &fakeSink{}
	allocator := testAllocator(t)
	publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	slice := sink.slices[SliceName(testDriver, testNode)]
	if slice == nil {
		t.Fatal("no slice published")
	}
	if slice.Spec.Driver != testDriver || slice.Spec.NodeName == nil || *slice.Spec.NodeName != testNode {
		t.Fatalf("slice spec = %+v", slice.Spec)
	}
	if slice.Spec.Pool.Name != testNode || slice.Spec.Pool.Generation != 1 || slice.Spec.Pool.ResourceSliceCount != 1 {
		t.Fatalf("pool = %+v", slice.Spec.Pool)
	}
	if len(slice.Spec.Devices) != 2 || slice.Spec.Devices[0].Name != "gpu-0" {
		t.Fatalf("devices = %+v", slice.Spec.Devices)
	}
	capacity := slice.Spec.Devices[1].Capacity[resourceapi.QualifiedName("mem")].Value
	if got := capacity.String(); got != "8Gi" {
		t.Fatalf("capacity = %s, want 8Gi", got)
	}
	// Refresh bumps the allocator generation and the slice follows it.
	if err := publisher.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 2 {
		t.Fatalf("generation = %d, want 2", got)
	}
	if pool, _ := allocator.Pool(testNode); pool.Generation != 2 {
		t.Fatalf("allocator generation = %d, want 2", pool.Generation)
	}
	// A restart seeds the allocator at the stored generation; republishing
	// the same device set uses that generation instead of lowering it.
	restored := testAllocatorAt(t, 5)
	republished := NewPublisher(testDriver, testNode, 2, 8192, restored, sink, slog.Default())
	if err := republished.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 5 {
		t.Fatalf("generation after restart = %d, want 5", got)
	}
}

// TestGRPCServeConformance covers the wire surface: the registration service's
// GetInfo and both DRA plugin calls over a real unix socket.
func TestGRPCServeConformance(t *testing.T) {
	allocator := testAllocator(t)
	server, _ := newTestServer(t, allocator, allocatedClaim("uid-1", driverResult("gpu-0")), nil)
	socketPath := filepath.Join(t.TempDir(), "dra.gpu-reconcile.io-reg.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = Serve(ctx, server, testDriver, socketPath, slog.Default())
	}()
	// Wait for the socket to appear.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(socketPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("socket never appeared")
		}
		time.Sleep(20 * time.Millisecond)
	}
	conn, err := grpc.NewClient("unix:"+socketPath, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	registerClient := registerapi.NewRegistrationClient(conn)
	info, err := registerClient.GetInfo(ctx, &registerapi.InfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if info.Type != registerapi.DRAPlugin || info.Name != testDriver {
		t.Fatalf("plugin info = %+v", info)
	}
	if len(info.SupportedVersions) != 1 || info.SupportedVersions[0] != drapb.DRAPluginService {
		t.Fatalf("supported versions = %v, want [%s]", info.SupportedVersions, drapb.DRAPluginService)
	}

	draClient := drapb.NewDRAPluginClient(conn)
	prepared, err := draClient.NodePrepareResources(ctx, &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := prepared.Claims["uid-1"]; got == nil || got.Error != "" || got.Devices[0].DeviceName != "gpu-0" {
		t.Fatalf("prepare response = %+v", got)
	}
	unprepared, err := draClient.NodeUnprepareResources(ctx, &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := unprepared.Claims["uid-1"]; got == nil || got.Error != "" {
		t.Fatalf("unprepare response = %+v", got)
	}
}
