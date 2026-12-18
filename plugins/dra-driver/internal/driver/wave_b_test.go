package driver

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/dra"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	resourceapi "k8s.io/api/resource/v1"
	drapb "k8s.io/kubelet/pkg/apis/dra/v1"
)

func modelCard(id, node string, memoryMiB int64, sliceCount int) model.Card {
	return model.Card{
		ID: id, Node: node, MemoryMiB: memoryMiB, SliceCount: sliceCount,
	}
}

func TestStateStoreMappingDigestPersistence(t *testing.T) {
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	entry := StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}
	if err := store.Add(entry); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	if err := store.RecordMappingDigest(digest); err != nil {
		t.Fatal(err)
	}
	if got, err := store.MappingDigest(); err != nil || got != digest {
		t.Fatalf("MappingDigest = %q, %v; want %q", got, err, digest)
	}
	if entries, err := store.Load(); err != nil || len(entries) != 1 || entries[0] != entry {
		t.Fatalf("entries after digest record = %+v, err=%v", entries, err)
	}
	// Add and RemoveClaim must preserve the digest.
	entry2 := StateEntry{ClaimUID: "uid-2", PodUID: "pod-2", Pool: testNode, Device: "gpu-1", Generation: 1}
	if err := store.Add(entry2); err != nil {
		t.Fatal(err)
	}
	if got, err := store.MappingDigest(); err != nil || got != digest {
		t.Fatalf("MappingDigest after Add = %q, %v; want %q", got, err, digest)
	}
	if err := store.RemoveClaim("uid-1"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.MappingDigest(); err != nil || got != digest {
		t.Fatalf("MappingDigest after RemoveClaim = %q, %v; want %q", got, err, digest)
	}
	if entries, err := store.Load(); err != nil || len(entries) != 1 || entries[0] != entry2 {
		t.Fatalf("entries after remove = %+v, err=%v", entries, err)
	}
	for _, bad := range []string{"", "has space", strings.Repeat("b", 129), "bad\n"} {
		if err := store.RecordMappingDigest(bad); err == nil {
			t.Fatalf("RecordMappingDigest accepted %q", bad)
		}
	}
	// Strict parsing rejects a malformed persisted digest instead of ignoring it.
	if err := os.WriteFile(store.Path, []byte(`{"entries":[],"mapping_digest":"bad digest"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MappingDigest(); err == nil {
		t.Fatal("MappingDigest accepted malformed persisted digest")
	}
}

func TestPrepareRecoversStaleClaimAfterPoolReplacement(t *testing.T) {
	allocator := testAllocatorAt(t, 1)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-stale-reprepare", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	req := &drapb.NodePrepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-stale-reprepare"}}}
	resp, err := server.NodePrepareResources(context.Background(), req)
	if err != nil || resp.Claims["uid-stale-reprepare"].Error != "" {
		t.Fatalf("initial prepare = %+v, err=%v", resp, err)
	}
	// Simulate a pool generation bump that leaves the allocated claim stale.
	if _, err := allocator.ReplacePool(testNode, dra.Pool{
		ID: testNode, Node: testNode, Generation: 2,
		Devices: []dra.Device{
			{ID: "gpu-0", Healthy: true, Card: modelCard("gpu-0", testNode, 8192, 1)},
			{ID: "gpu-1", Healthy: true, Card: modelCard("gpu-1", testNode, 8192, 1)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if claim, ok := allocator.Get("uid-stale-reprepare/gpu-0"); !ok || claim.State != dra.ClaimStale {
		t.Fatalf("claim after pool replacement = %+v, %v; want stale", claim, ok)
	}
	// Re-preparing must release the stale record and allocate at generation 2
	// instead of failing permanently with "already stale".
	resp, err = server.NodePrepareResources(context.Background(), req)
	if err != nil || resp.Claims["uid-stale-reprepare"] == nil || resp.Claims["uid-stale-reprepare"].Error != "" {
		t.Fatalf("re-prepare stale claim = %+v, err=%v", resp, err)
	}
	claim, ok := allocator.Get("uid-stale-reprepare/gpu-0")
	if !ok || claim.State != dra.ClaimAllocated || claim.Generation != 2 || claim.DeviceID != "gpu-0" {
		t.Fatalf("re-prepared claim = %+v, %v; want allocated generation 2", claim, ok)
	}
	if entries, err := store.Load(); err != nil || len(entries) != 1 || entries[0].Generation != 2 {
		t.Fatalf("state entries after stale re-prepare = %+v, err=%v; want generation 2", entries, err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after stale re-prepare: %v", violations)
	}
}

func TestUnprepareReleasesStaleClaim(t *testing.T) {
	allocator := testAllocatorAt(t, 1)
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-stale-unprepare", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	req := &drapb.NodePrepareResourcesRequest{Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-stale-unprepare"}}}
	if resp, err := server.NodePrepareResources(context.Background(), req); err != nil || resp.Claims["uid-stale-unprepare"].Error != "" {
		t.Fatalf("prepare = %+v, err=%v", resp, err)
	}
	if _, err := allocator.ReplacePool(testNode, dra.Pool{
		ID: testNode, Node: testNode, Generation: 2,
		Devices: []dra.Device{
			{ID: "gpu-0", Healthy: true, Card: modelCard("gpu-0", testNode, 8192, 1)},
			{ID: "gpu-1", Healthy: true, Card: modelCard("gpu-1", testNode, 8192, 1)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	unresp, err := server.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-stale-unprepare"}},
	})
	if err != nil || unresp.Claims["uid-stale-unprepare"] == nil || unresp.Claims["uid-stale-unprepare"].Error != "" {
		t.Fatalf("unprepare stale claim = %+v, err=%v", unresp, err)
	}
	claim, ok := allocator.Get("uid-stale-unprepare/gpu-0")
	if !ok || claim.State != dra.ClaimReleased {
		t.Fatalf("stale claim after unprepare = %+v, %v; want released", claim, ok)
	}
	if entries, err := store.Load(); err != nil || len(entries) != 0 {
		t.Fatalf("state after stale unprepare = %+v, err=%v", entries, err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after stale unprepare: %v", violations)
	}
}

func TestPublisherRefreshSerializesWithPrepare(t *testing.T) {
	allocator := testAllocatorAt(t, 1)
	sink := &fakeSink{}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
	publisher.SetPreparedState(store)
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	writer := &CDIWriter{Dir: t.TempDir(), DriverName: testDriver, DeviceNodePrefix: "/dev/gpu-reconcile-fake-"}
	getClaim := func(context.Context, string, string) (*resourceapi.ResourceClaim, error) {
		return allocatedClaim("uid-race", driverResult("gpu-0")), nil
	}
	server, err := NewServer(testDriver, testNode, allocator, writer, store, getClaim, slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	allocated := make(chan struct{})
	releasePrepare := make(chan struct{})
	server.testAfterAllocate = func() {
		close(allocated)
		<-releasePrepare
	}
	refreshBeforeLock := make(chan struct{})
	publisher.testHookBeforeLock = func() {
		close(refreshBeforeLock)
	}

	type prepareResult struct {
		resp *drapb.NodePrepareResourcesResponse
		err  error
	}
	prepareDone := make(chan prepareResult, 1)
	go func() {
		resp, err := server.NodePrepareResources(context.Background(), &drapb.NodePrepareResourcesRequest{
			Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-race"}},
		})
		prepareDone <- prepareResult{resp: resp, err: err}
	}()
	<-allocated
	if unlock, ok := allocator.TryLockLifecycle(); ok {
		unlock()
		t.Fatal("prepare did not hold the allocator lifecycle lock across allocation and state persistence")
	}

	refreshDone := make(chan error, 1)
	go func() { refreshDone <- publisher.Refresh(context.Background()) }()
	<-refreshBeforeLock
	select {
	case err := <-refreshDone:
		t.Fatalf("Refresh completed while prepare held the lifecycle lock: %v", err)
	default:
	}
	if pool, _ := allocator.Pool(testNode); pool.Generation != 1 {
		t.Fatalf("generation changed while prepare was paused: %d", pool.Generation)
	}

	close(releasePrepare)
	res := <-prepareDone
	if res.err != nil || res.resp.Claims["uid-race"] == nil || res.resp.Claims["uid-race"].Error != "" {
		t.Fatalf("prepare = %+v, err=%v", res.resp, res.err)
	}
	refreshErr := <-refreshDone
	if refreshErr == nil || !strings.Contains(refreshErr.Error(), "prepared claim") {
		t.Fatalf("Refresh after prepare = %v, want prepared-claim refusal", refreshErr)
	}
	if pool, _ := allocator.Pool(testNode); pool.Generation != 1 {
		t.Fatalf("generation after blocked refresh = %d, want 1", pool.Generation)
	}
	if slice := sink.slices[SliceName(testDriver, testNode)]; slice == nil || slice.Spec.Pool.Generation != 1 {
		t.Fatalf("slice after blocked refresh = %+v, want generation 1", slice)
	}
	entries, err := store.Load()
	if err != nil || len(entries) != 1 || entries[0].ClaimUID != "uid-race" || entries[0].Generation != 1 {
		t.Fatalf("state after serialized prepare/refresh = %+v, err=%v", entries, err)
	}
	claim, ok := allocator.Get("uid-race/gpu-0")
	if !ok || claim.State != dra.ClaimAllocated || claim.Generation != 1 {
		t.Fatalf("claim after serialized prepare/refresh = %+v, %v", claim, ok)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate: %v", violations)
	}
	if _, err := server.NodeUnprepareResources(context.Background(), &drapb.NodeUnprepareResourcesRequest{
		Claims: []*drapb.Claim{{Namespace: "default", Name: "claim-1", Uid: "uid-race"}},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPublisherRefusesMappingDigestChangeUntilReset(t *testing.T) {
	devices := mappedCardDevices()
	allocator := mappedAllocatorAt(t, 1, devices)
	sink := &fakeSink{}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	initial := NewPublisherWithDevices(testDriver, testNode, devices, allocator, sink, slog.Default())
	initial.SetPreparedState(store)
	if err := initial.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	digest, err := store.MappingDigest()
	if err != nil || digest == "" {
		t.Fatalf("persisted mapping digest = %q, err=%v", digest, err)
	}
	sliceName := SliceName(testDriver, testNode)
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 1 {
		t.Fatalf("initial generation = %d, want 1", got)
	}

	// A restart with a changed mapping and no prepared entries must still fail
	// closed: an allocated-but-unprepared claim cannot carry the old mapping
	// identity or generation in Kubernetes AllocationResult.
	changed := mappedCardDevices()
	changed[0].Card.Form = "vgpu"
	changed[0].Card.UUID = "GPU-CHANGED"
	changedAllocator := mappedAllocatorAt(t, 1, changed)
	restarted := NewPublisherWithDevices(testDriver, testNode, changed, changedAllocator, sink, slog.Default())
	restarted.SetPreparedState(store)
	err = restarted.Publish(context.Background())
	if err == nil || !strings.Contains(err.Error(), "mapping digest") {
		t.Fatalf("changed mapping publish error = %v, want mapping digest refusal", err)
	}
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 1 {
		t.Fatalf("slice generation after refused mapping change = %d, want 1", got)
	}
	requireAttribute(t, sink.slices[sliceName].Spec.Devices[0], attributeForm, "whole")
	if pool, _ := changedAllocator.Pool(testNode); pool.Generation != 1 {
		t.Fatalf("allocator generation after refused mapping change = %d, want 1", pool.Generation)
	}
	// Refresh must refuse before bumping the allocator generation too.
	if err := restarted.Refresh(context.Background()); err == nil || !strings.Contains(err.Error(), "mapping digest") {
		t.Fatalf("Refresh with changed mapping error = %v, want mapping digest refusal", err)
	}
	if pool, _ := changedAllocator.Pool(testNode); pool.Generation != 1 {
		t.Fatalf("allocator generation after refused refresh = %d, want 1", pool.Generation)
	}

	// Removing the persisted state after draining acknowledges the mapping
	// change; the new mapping is published at the next generation and its
	// digest becomes the new baseline.
	if err := os.Remove(store.Path); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Publish(context.Background()); err != nil {
		t.Fatalf("Publish after removing persisted state: %v", err)
	}
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 2 {
		t.Fatalf("generation after acknowledged mapping change = %d, want 2", got)
	}
	requireAttribute(t, sink.slices[sliceName].Spec.Devices[0], attributeForm, "vgpu")
	requireAttribute(t, sink.slices[sliceName].Spec.Devices[0], attributeCardUUID, "GPU-CHANGED")
	newDigest, err := store.MappingDigest()
	if err != nil || newDigest == "" || newDigest == digest {
		t.Fatalf("mapping digest after change = %q, err=%v; want new non-empty digest", newDigest, err)
	}
}

func TestPublisherMappingDigestAllowsSameMappingRefresh(t *testing.T) {
	devices := mappedCardDevices()
	allocator := mappedAllocatorAt(t, 1, devices)
	sink := &fakeSink{}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	publisher := NewPublisherWithDevices(testDriver, testNode, devices, allocator, sink, slog.Default())
	publisher.SetPreparedState(store)
	if err := publisher.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := publisher.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh with unchanged mapping: %v", err)
	}
	if got := sink.slices[SliceName(testDriver, testNode)].Spec.Pool.Generation; got != 2 {
		t.Fatalf("generation after refresh = %d, want 2", got)
	}
	if digest, err := store.MappingDigest(); err != nil || digest == "" {
		t.Fatalf("digest after refresh = %q, err=%v", digest, err)
	}
}
