package dra

import (
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func testDevice(id, node string) Device {
	return Device{
		ID:      id,
		Healthy: true,
		Card:    model.Card{ID: "card-" + id, Node: node, MemoryMiB: 8192, SliceCount: 8},
	}
}

func testPool(id, node string, generation int64, devices ...Device) Pool {
	return Pool{ID: id, Node: node, Generation: generation, Devices: devices}
}

func testClaim(uid string) Claim {
	return Claim{UID: uid, PodUID: "pod-" + uid, Node: "node-a", Slices: 1, MemoryMiB: 1024}
}

func newTestAllocator(t *testing.T, devices ...Device) *Allocator {
	t.Helper()
	allocator, err := New([]Pool{testPool("pool-a", "node-a", 1, devices...)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return allocator
}

func TestAllocateIsDeterministicAndExclusive(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-b", "node-a"), testDevice("device-a", "node-a"))
	first, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != "device-a" {
		t.Fatalf("first device = %q, want device-a", first.DeviceID)
	}
	second, err := allocator.Allocate(testClaim("claim-2"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if second.DeviceID != "device-b" {
		t.Fatalf("second device = %q, want device-b", second.DeviceID)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate: %v", violations)
	}
}

func TestAllocateIsIdempotent(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	first, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	second, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != second.DeviceID || len(allocator.Claims()) != 1 {
		t.Fatalf("idempotent allocation changed state: first=%+v second=%+v claims=%d", first, second, len(allocator.Claims()))
	}
	if _, err := allocator.Allocate(Claim{UID: "claim-1", Node: "node-a", Slices: 2, MemoryMiB: 1024}, 1000); err == nil {
		t.Fatal("expected a changed-request error")
	}
}

func TestReleaseFreesDevice(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err != nil {
		t.Fatal(err)
	}
	released, ok := allocator.Release("claim-1")
	if !ok || released.State != ClaimReleased {
		t.Fatalf("release = %+v, %v", released, ok)
	}
	if _, ok := allocator.Release("claim-1"); ok {
		t.Fatal("second release should return false")
	}
	next, err := allocator.Allocate(testClaim("claim-2"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if next.DeviceID != "device-a" {
		t.Fatalf("released device not reused: %+v", next)
	}
}

type fixedProtector map[string]bool

func (p fixedProtector) InUse(deviceID string) bool { return p[deviceID] }

func TestSkipsUnhealthyNotReadyAndProtected(t *testing.T) {
	unhealthy := testDevice("device-a", "node-a")
	unhealthy.Healthy = false
	notReady := testDevice("device-b", "node-a")
	notReady.ReadyAtMillis = 2000
	protected := testDevice("device-c", "node-a")
	free := testDevice("device-d", "node-a")
	allocator, err := New([]Pool{testPool("pool-a", "node-a", 1, unhealthy, notReady, protected, free)}, fixedProtector{"device-c": true})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if claim.DeviceID != "device-d" {
		t.Fatalf("device = %q, want device-d", claim.DeviceID)
	}
	late, err := allocator.Allocate(testClaim("claim-2"), 2000)
	if err != nil {
		t.Fatal(err)
	}
	if late.DeviceID != "device-b" && late.DeviceID != "device-d" {
		t.Fatalf("late allocation = %q", late.DeviceID)
	}
}

func TestPoolGenerationInvalidatesClaims(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	claim, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-new", "node-a")))
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 1 || stale[0].UID != claim.UID || stale[0].State != ClaimStale {
		t.Fatalf("stale claims = %+v", stale)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after replacement: %v", violations)
	}
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("reallocating a stale claim error = %v", err)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2)); err == nil {
		t.Fatal("expected a non-newer generation error")
	}
}

func TestRejectsTooLargeRequest(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	claim := testClaim("claim-1")
	claim.MemoryMiB = 9000
	if _, err := allocator.Allocate(claim, 1000); err == nil {
		t.Fatal("expected an insufficient-capacity error")
	}
}

func TestNewRejectsDuplicateDevice(t *testing.T) {
	_, err := New([]Pool{
		testPool("pool-a", "node-a", 1, testDevice("device-a", "node-a")),
		testPool("pool-b", "node-b", 1, testDevice("device-a", "node-b")),
	}, nil)
	if err == nil {
		t.Fatal("expected a duplicate device error")
	}
}

func TestFakeDriverPrepareUnprepare(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	driver := NewDriver(allocator)
	claim := testClaim("claim-1")
	first, err := driver.NodePrepareResources(claim, 1000)
	if err != nil {
		t.Fatal(err)
	}
	second, err := driver.NodePrepareResources(claim, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != second.DeviceID {
		t.Fatalf("prepare is not idempotent: %+v vs %+v", first, second)
	}
	if _, ok := driver.Prepared("claim-1"); !ok {
		t.Fatal("claim is not recorded as prepared")
	}
	if err := driver.NodeUnprepareResources("claim-1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := driver.Prepared("claim-1"); ok {
		t.Fatal("claim is still prepared")
	}
	if err := driver.NodeUnprepareResources("claim-1"); err != nil {
		t.Fatalf("unprepare should be idempotent: %v", err)
	}
	if claim, ok := allocator.Get("claim-1"); !ok || claim.State != ClaimReleased {
		t.Fatalf("allocator claim = %+v, %v", claim, ok)
	}
}

func TestDriverPrepareReplayValidatesRequestAndGeneration(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"), testDevice("device-b", "node-a"))
	driver := NewDriver(allocator)
	base := testClaim("claim-1")
	first, err := driver.NodePrepareResources(base, 1000)
	if err != nil {
		t.Fatal(err)
	}
	changedPod := base
	changedPod.PodUID = "pod-other"
	if _, err := driver.NodePrepareResources(changedPod, 1000); err == nil {
		t.Fatal("changed PodUID replay was accepted")
	}
	changedRequest := base
	changedRequest.MemoryMiB = 2048
	if _, err := driver.NodePrepareResources(changedRequest, 1000); err == nil {
		t.Fatal("changed request replay was accepted")
	}
	changedPin := base
	changedPin.DeviceID = "device-b"
	changedPin.PoolID = first.PoolID
	changedPin.Generation = first.Generation
	if _, err := driver.NodePrepareResources(changedPin, 1000); err == nil {
		t.Fatal("changed device pin replay was accepted")
	}
	changedGeneration := base
	changedGeneration.Generation = first.Generation + 1
	if _, err := driver.NodePrepareResources(changedGeneration, 1000); err == nil {
		t.Fatal("changed generation replay was accepted")
	}
	replay, err := driver.NodePrepareResources(base, 1000)
	if err != nil || replay.DeviceID != first.DeviceID {
		t.Fatalf("identical replay = %+v, %v", replay, err)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-new", "node-a"))); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.NodePrepareResources(base, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("replay after pool replacement error = %v, want stale", err)
	}
	if err := driver.NodeUnprepareResources("claim-1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := driver.Prepared("claim-1"); ok {
		t.Fatal("stale claim remained prepared")
	}
}

func TestAllocatePinnedDevice(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"), testDevice("device-b", "node-a"))
	pinned := Claim{UID: "claim-1", PodUID: "pod-1", Node: "node-a", Slices: 1, MemoryMiB: 1024, DeviceID: "device-b", PoolID: "pool-a", Generation: 1}
	first, err := allocator.Allocate(pinned, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != "device-b" {
		t.Fatalf("pinned device = %q, want device-b", first.DeviceID)
	}
	// Re-preparing the same allocation is idempotent.
	if _, err := allocator.Allocate(pinned, 1000); err != nil {
		t.Fatalf("re-allocate pinned claim: %v", err)
	}
	// Re-preparing with a different device must be rejected.
	changed := pinned
	changed.DeviceID = "device-a"
	if _, err := allocator.Allocate(changed, 1000); err == nil {
		t.Fatal("expected a changed-device error")
	}
	// A second claim cannot pin the taken device.
	second := pinned
	second.UID = "claim-2"
	second.PodUID = "pod-2"
	if _, err := allocator.Allocate(second, 1000); err == nil {
		t.Fatal("expected a double-claim error")
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate: %v", violations)
	}
}

func TestAllocatePinnedRejectsBadIdentity(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	cases := []struct {
		name  string
		claim Claim
	}{
		{"incomplete pin", Claim{UID: "c", Node: "node-a", DeviceID: "device-a"}},
		{"unknown pool", Claim{UID: "c", Node: "node-a", DeviceID: "device-a", PoolID: "pool-z", Generation: 1}},
		{"wrong node", Claim{UID: "c", Node: "node-b", DeviceID: "device-a", PoolID: "pool-a", Generation: 1}},
		{"stale generation", Claim{UID: "c", Node: "node-a", DeviceID: "device-a", PoolID: "pool-a", Generation: 2}},
		{"unknown device", Claim{UID: "c", Node: "node-a", DeviceID: "device-z", PoolID: "pool-a", Generation: 1}},
	}
	for _, testCase := range cases {
		if _, err := allocator.Allocate(testCase.claim, 1000); err == nil {
			t.Fatalf("%s: expected an error", testCase.name)
		}
	}
	if _, err := allocator.Allocate(Claim{UID: "c2", Node: "node-a", DeviceID: "device-a", PoolID: "pool-a", Generation: 1}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-a", "node-a"))); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.Allocate(Claim{UID: "c2", Node: "node-a", DeviceID: "device-a", PoolID: "pool-a", Generation: 1}, 1000); err == nil {
		t.Fatal("expected a terminal stale-claim error")
	}
}
