package dra

import (
	"strings"
	"testing"
)

func TestReleaseStaleClaimAllowsReallocation(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err != nil {
		t.Fatal(err)
	}
	stale, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-new", "node-a")))
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 1 || stale[0].State != ClaimStale {
		t.Fatalf("stale claims = %+v", stale)
	}

	released, ok := allocator.Release("claim-1")
	if !ok || released.State != ClaimReleased {
		t.Fatalf("Release(stale) = %+v, %v; want released", released, ok)
	}
	if _, ok := allocator.Release("claim-1"); ok {
		t.Fatal("second Release of stale claim should be false")
	}
	reallocated, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatalf("reallocate released claim: %v", err)
	}
	if reallocated.State != ClaimAllocated || reallocated.DeviceID != "device-new" || reallocated.Generation != 2 {
		t.Fatalf("reallocated claim = %+v, want active generation 2 on device-new", reallocated)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after stale reclaim: %v", violations)
	}
}

func TestAllocatePinnedReplacesStaleClaimAtNewGeneration(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-b", "node-a"))); err != nil {
		t.Fatal(err)
	}
	pinned := testClaim("claim-1")
	pinned.DeviceID = "device-b"
	pinned.PoolID = "pool-a"
	pinned.Generation = 2
	got, err := allocator.Allocate(pinned, 1000)
	if err != nil {
		t.Fatalf("pinned newer-generation overwrite of stale claim: %v", err)
	}
	if got.State != ClaimAllocated || got.DeviceID != "device-b" || got.Generation != 2 {
		t.Fatalf("pinned claim = %+v, want allocated device-b at generation 2", got)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after pinned overwrite: %v", violations)
	}

	// A stale pin at the old generation still fails closed.
	allocator2 := newTestAllocator(t, testDevice("device-a", "node-a"))
	if _, err := allocator2.Allocate(testClaim("claim-2"), 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator2.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-b", "node-a"))); err != nil {
		t.Fatal(err)
	}
	oldPin := testClaim("claim-2")
	oldPin.DeviceID = "device-a"
	oldPin.PoolID = "pool-a"
	oldPin.Generation = 1
	if _, err := allocator2.Allocate(oldPin, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("old-generation pin error = %v, want stale", err)
	}
	if claim, ok := allocator2.Get("claim-2"); !ok || claim.State != ClaimStale {
		t.Fatalf("old-generation pin mutated stale record: %+v, %v", claim, ok)
	}
}

func TestDriverReprepareAfterStaleRelease(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"), testDevice("device-b", "node-a"))
	driver := NewDriver(allocator)
	base := testClaim("claim-1")
	first, err := driver.NodePrepareResources(base, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-new", "node-a"))); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.NodePrepareResources(base, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale replay error = %v, want stale", err)
	}
	if err := driver.NodeUnprepareResources("claim-1"); err != nil {
		t.Fatal(err)
	}
	if claim, ok := allocator.Get("claim-1"); !ok || claim.State != ClaimReleased {
		t.Fatalf("stale claim after unprepare = %+v, %v; want released", claim, ok)
	}
	reprepared, err := driver.NodePrepareResources(base, 1000)
	if err != nil {
		t.Fatalf("re-prepare after stale release: %v", err)
	}
	if reprepared.DeviceID != "device-new" || reprepared.Generation != 2 || reprepared.State != ClaimAllocated {
		t.Fatalf("re-prepared claim = %+v, want device-new at generation 2", reprepared)
	}
	if reprepared.DeviceID == first.DeviceID {
		t.Fatalf("re-prepare reused stale device %q", first.DeviceID)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after re-prepare: %v", violations)
	}
}
