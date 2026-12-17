package driver

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	resourceapi "k8s.io/api/resource/v1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

func TestStateStoreStrictValidationAndUpdate(t *testing.T) {
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	original := StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}
	if err := store.Add(original); err != nil {
		t.Fatal(err)
	}
	updated := original
	updated.PodUID = "pod-2"
	updated.Generation = 2
	if err := store.Add(updated); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0] != updated {
		t.Fatalf("entries after update = %+v, want [%+v]", entries, updated)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(store.Path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("state file mode = %o, want 600", mode)
		}
	}

	invalid := []StateEntry{
		{ClaimUID: "", PodUID: "pod", Pool: testNode, Device: "gpu-0", Generation: 1},
		{ClaimUID: "uid", PodUID: "pod", Pool: "", Device: "gpu-0", Generation: 1},
		{ClaimUID: "uid", PodUID: "pod", Pool: testNode, Device: "", Generation: 1},
		{ClaimUID: "uid", PodUID: "pod", Pool: testNode, Device: "gpu-0", Generation: -1},
	}
	for _, entry := range invalid {
		if err := store.Add(entry); err == nil {
			t.Fatalf("Add(%+v) unexpectedly succeeded", entry)
		}
	}

	corrupt := []string{
		`{"entries":[{"claimUid":"uid","podUid":"pod","pool":"node-a","device":"gpu-0","generation":1}],"extra":true}`,
		`{"entries":[{"claimUid":"uid","podUid":"pod","pool":"node-a","device":"gpu-0","generation":1}]} {}`,
		`{"entries":[{"claimUid":"uid","podUid":"pod","pool":"node-a","device":"gpu-0","generation":1},{"claimUid":"uid","podUid":"pod","pool":"node-a","device":"gpu-0","generation":2}]}`,
		`{"entries":[{"claimUid":"uid","podUid":"pod","pool":"node-a","device":"gpu-0","generation":-1}]}`,
	}
	for _, body := range corrupt {
		if err := os.WriteFile(store.Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(); err == nil {
			t.Fatalf("Load accepted corrupt state %s", body)
		}
		if err := store.Add(original); err == nil {
			t.Fatalf("Add accepted corrupt state %s", body)
		}
	}
}

func TestCDIRejectsInvalidDevices(t *testing.T) {
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	if err := writer.Write("", []PreparedDevice{{DeviceName: "gpu-0"}}); err == nil {
		t.Fatal("Write accepted an empty claim UID")
	}
	if err := writer.Write("uid-1", []PreparedDevice{{DeviceName: ""}}); err == nil {
		t.Fatal("Write accepted an empty device name")
	}
	if err := writer.Write("uid-1", []PreparedDevice{{DeviceName: "gpu-0"}, {DeviceName: "gpu-0"}}); err == nil {
		t.Fatal("Write accepted a duplicate device")
	}
	entries, err := os.ReadDir(writer.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid writes left %d files", len(entries))
	}
}

func TestServerConcurrentPrepareAndUnprepare(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-1", driverResult("gpu-0"), driverResult("gpu-1")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	const workers = 8
	run := func(fn func() string) []string {
		errs := make([]string, workers)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = fn()
			}(i)
		}
		wg.Wait()
		return errs
	}
	prepare := &drapb.NodePrepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}}}
	for _, msg := range run(func() string {
		resp, err := server.NodePrepareResources(context.Background(), prepare)
		if err != nil {
			return err.Error()
		}
		if claim := resp.Claims["uid-1"]; claim == nil {
			return "missing response"
		} else {
			return claim.Error
		}
	}) {
		if msg != "" {
			t.Fatalf("concurrent prepare failed: %s", msg)
		}
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("allocator invalid after concurrent prepare: %v", violations)
	}
	entries, err := store.Load()
	if err != nil || len(entries) != 2 {
		t.Fatalf("state entries after concurrent prepare = %+v, err=%v", entries, err)
	}
	unprepare := &drapb.NodeUnprepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}}}
	for _, msg := range run(func() string {
		resp, err := server.NodeUnprepareResources(context.Background(), unprepare)
		if err != nil {
			return err.Error()
		}
		if claim := resp.Claims["uid-1"]; claim == nil {
			return "missing response"
		} else {
			return claim.Error
		}
	}) {
		if msg != "" {
			t.Fatalf("concurrent unprepare failed: %s", msg)
		}
	}
	entries, err = store.Load()
	if err != nil || len(entries) != 0 {
		t.Fatalf("state entries after concurrent unprepare = %+v, err=%v", entries, err)
	}
	for _, claim := range allocator.Claims() {
		if claim.State != dra.ClaimReleased {
			t.Fatalf("claim %s state = %s, want released", claim.UID, claim.State)
		}
	}
}

func TestPrepareWithoutClaimGetterOrNilClaim(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	req := &drapb.NodePrepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}}}
	server, err := NewServer(testDriver, testNode, allocator, writer, nil, nil, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.NodePrepareResources(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"] == nil || !strings.Contains(resp.Claims["uid-1"].Error, "getter") {
		t.Fatalf("nil getter response = %+v, want getter error", resp.Claims["uid-1"])
	}
	nilGetter := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) { return nil, nil }
	server2, err := NewServer(testDriver, testNode, allocator, writer, nil, nilGetter, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	resp, err = server2.NodePrepareResources(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"] == nil || !strings.Contains(resp.Claims["uid-1"].Error, "no claim") {
		t.Fatalf("nil claim response = %+v, want no-claim error", resp.Claims["uid-1"])
	}
	// Nil request and nil claim entries must not panic.
	if _, err := server.NodePrepareResources(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{Claims: []*drapb.Claim{nil}}); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareRejectsDuplicateAllocationResults(t *testing.T) {
	allocator := testAllocator(t)
	server, _ := newTestServer(t, allocator, allocatedClaim("uid-1", driverResult("gpu-0"), driverResult("gpu-0")), nil)
	resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"] == nil || !strings.Contains(resp.Claims["uid-1"].Error, "repeats") {
		t.Fatalf("duplicate allocation response = %+v, want repeat error", resp.Claims["uid-1"])
	}
}

func TestPublisherDetectsAttributeAndOrderChanges(t *testing.T) {
	sink := &fakeSink{}
	allocator := testAllocator(t)
	publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	sliceName := SliceName(testDriver, testNode)
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 1 {
		t.Fatalf("initial generation = %d, want 1", got)
	}
	// Reordering the same devices must not bump the generation.
	publisher.devices[0], publisher.devices[1] = publisher.devices[1], publisher.devices[0]
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 1 {
		t.Fatalf("generation after reorder = %d, want 1", got)
	}
	// An attribute-only change is still a device-set change and must bump.
	key := resourceapi.QualifiedName("gpu-reconcile.io/type")
	publisher.devices[0].Attributes[key] = resourceapi.DeviceAttribute{StringValue: ptrTo("changed")}
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 2 {
		t.Fatalf("generation after attribute change = %d, want 2", got)
	}
	stored := sink.slices[sliceName].Spec.Devices[0].Attributes[key].StringValue
	if stored == nil || *stored != "changed" {
		t.Fatalf("published attribute = %+v, want changed", stored)
	}
}

func TestSliceEqualComparesDeviceContents(t *testing.T) {
	base := &resourceapi.ResourceSlice{}
	base.Spec.Driver = testDriver
	base.Spec.NodeName = ptrTo(testNode)
	base.Spec.Pool = resourceapi.ResourcePool{Name: testNode, Generation: 1, ResourceSliceCount: 1}
	base.Spec.Devices = []resourceapi.Device{{Name: "gpu-0"}}
	same := base.DeepCopy()
	if !sliceEqual(base, same) {
		t.Fatal("identical slices reported unequal")
	}
	renamed := base.DeepCopy()
	renamed.Spec.Devices = []resourceapi.Device{{Name: "gpu-1"}}
	if sliceEqual(base, renamed) {
		t.Fatal("device rename with same count reported equal")
	}
	attributed := base.DeepCopy()
	attributed.Spec.Devices[0].Attributes = map[resourceapi.QualifiedName]resourceapi.DeviceAttribute{
		"gpu-reconcile.io/type": {StringValue: ptrTo("fake-gpu")},
	}
	if sliceEqual(base, attributed) {
		t.Fatal("attribute change reported equal")
	}
}
