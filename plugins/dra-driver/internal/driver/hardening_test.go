package driver

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	resourceapi "k8s.io/api/resource/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1beta1"
)

func TestRecoverPreservesMultiDeviceCDISpec(t *testing.T) {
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
	for _, device := range []string{"gpu-0", "gpu-1"} {
		if err := store.Add(StateEntry{
			ClaimUID: "uid-multi", PodUID: "pod-1", Pool: testNode, Device: device, Generation: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := server.Recover(); err != nil {
		t.Fatal(err)
	}
	for _, device := range []string{"gpu-0", "gpu-1"} {
		claim, ok := allocator.Get("uid-multi/" + device)
		if !ok || claim.State != dra.ClaimAllocated || claim.DeviceID != device {
			t.Fatalf("recovered claim %s = %+v, %v", device, claim, ok)
		}
	}
	spec, err := os.ReadFile(writer.specPath("uid-multi"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"name: gpu-0", "name: gpu-1"} {
		if !strings.Contains(string(spec), want) {
			t.Fatalf("recovered multi-device CDI spec misses %q:\n%s", want, spec)
		}
	}
	if entries, err := store.Load(); err != nil || len(entries) != 2 {
		t.Fatalf("state entries after recovery = %+v, err=%v", entries, err)
	}
	if err := server.Recover(); err != nil {
		t.Fatalf("second recovery: %v", err)
	}
	spec, err = os.ReadFile(writer.specPath("uid-multi"))
	if err != nil || !strings.Contains(string(spec), "name: gpu-0") || !strings.Contains(string(spec), "name: gpu-1") {
		t.Fatalf("multi-device spec after second recovery = %q, err=%v", spec, err)
	}
}

func TestUnprepareStateFailureKeepsAllocationAndRetries(t *testing.T) {
	allocator := testAllocator(t)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	stateStore := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-1", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, stateStore, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	req := &drapb.NodePrepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", UID: "uid-1"}},
	}
	if resp, err := server.NodePrepareResources(context.Background(), req); err != nil || resp.Claims["uid-1"].Error != "" {
		t.Fatalf("prepare = %+v, %v", resp, err)
	}
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	server.state = &StateStore{Path: filepath.Join(blocked, "state.json")}
	unprepare := &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", UID: "uid-1"}},
	}
	resp, err := server.NodeUnprepareResources(context.Background(), unprepare)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error == "" || !strings.Contains(resp.Claims["uid-1"].Error, "state") {
		t.Fatalf("unprepare with failing state removal = %+v, want state error", resp.Claims["uid-1"])
	}
	if claim, ok := allocator.Get("uid-1/gpu-0"); !ok || claim.State != dra.ClaimAllocated {
		t.Fatalf("claim after failed state removal = %+v, %v; want allocated", claim, ok)
	}
	server.state = stateStore
	resp, err = server.NodeUnprepareResources(context.Background(), unprepare)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Claims["uid-1"].Error != "" {
		t.Fatalf("retry unprepare error = %s", resp.Claims["uid-1"].Error)
	}
	if entries, err := stateStore.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("state entries after unprepare retry = %+v, err=%v", entries, err)
	}
	if claim, ok := allocator.Get("uid-1/gpu-0"); !ok || claim.State != dra.ClaimReleased {
		t.Fatalf("claim after unprepare retry = %+v, %v; want released", claim, ok)
	}
	if _, err := os.Stat(writer.specPath("uid-1")); !os.IsNotExist(err) {
		t.Fatalf("CDI spec exists after unprepare retry: %v", err)
	}
}

var resourceSliceResource = schema.GroupResource{Group: "resource.k8s.io", Resource: "resourceslices"}

type racingSliceClient struct {
	slice       *resourceapi.ResourceSlice
	createCalls int
}

func (c *racingSliceClient) Get(_ context.Context, name string, _ metav1.GetOptions) (*resourceapi.ResourceSlice, error) {
	if c.slice == nil || c.slice.Name != name {
		return nil, apierrors.NewNotFound(resourceSliceResource, name)
	}
	return c.slice.DeepCopy(), nil
}

func (c *racingSliceClient) Create(_ context.Context, want *resourceapi.ResourceSlice, _ metav1.CreateOptions) (*resourceapi.ResourceSlice, error) {
	c.createCalls++
	if c.slice == nil {
		raced := want.DeepCopy()
		raced.Spec.Pool.Generation = want.Spec.Pool.Generation - 1
		c.slice = raced
	}
	return nil, apierrors.NewAlreadyExists(resourceSliceResource, want.Name)
}

func (c *racingSliceClient) Update(_ context.Context, updated *resourceapi.ResourceSlice, _ metav1.UpdateOptions) (*resourceapi.ResourceSlice, error) {
	c.slice = updated.DeepCopy()
	return c.slice.DeepCopy(), nil
}

func TestClientSinkEnsureRetriesCreateRace(t *testing.T) {
	client := &racingSliceClient{}
	sink := &ClientSink{Slices: client}
	want := &resourceapi.ResourceSlice{
		ObjectMeta: metav1.ObjectMeta{Name: "slice-race"},
		Spec: resourceapi.ResourceSliceSpec{
			Driver:   testDriver,
			NodeName: testNode,
			Pool: resourceapi.ResourcePool{
				Name: testNode, Generation: 2, ResourceSliceCount: 1,
			},
			Devices: []resourceapi.Device{{Name: "gpu-0"}},
		},
	}
	if err := sink.Ensure(context.Background(), want); err != nil {
		t.Fatalf("Ensure after AlreadyExists race: %v", err)
	}
	if client.createCalls != 1 {
		t.Fatalf("create calls = %d, want 1", client.createCalls)
	}
	if client.slice == nil || client.slice.Spec.Pool.Generation != 2 {
		t.Fatalf("stored slice after Ensure = %+v, want generation 2", client.slice)
	}
	if !sliceEqual(client.slice, want) {
		t.Fatalf("stored slice does not match wanted spec: %+v vs %+v", client.slice.Spec, want.Spec)
	}
}
