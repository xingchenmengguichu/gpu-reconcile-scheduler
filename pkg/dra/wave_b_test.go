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

func TestReplacePoolStaleClaimBlocksAllocationUntilRelease(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err != nil {
		t.Fatal(err)
	}
	stale, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-a", "node-a")))
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 1 || stale[0].UID != "claim-1" || stale[0].State != ClaimStale {
		t.Fatalf("stale claims = %+v", stale)
	}
	if _, err := allocator.Allocate(testClaim("claim-2"), 1000); err == nil {
		t.Fatal("new claim was allocated a device still held by a stale claim")
	}
	if _, ok := allocator.Get("claim-2"); ok {
		t.Fatal("rejected allocation left a claim record")
	}
	if claim, ok := allocator.Get("claim-1"); !ok || claim.State != ClaimStale ||
		claim.DeviceID != "device-a" || claim.PoolID != "pool-a" || claim.Generation != 1 {
		t.Fatalf("stale claim was mutated by rejected allocation: %+v, %v", claim, ok)
	}
	pinned := testClaim("claim-2")
	pinned.DeviceID = "device-a"
	pinned.PoolID = "pool-a"
	pinned.Generation = 2
	if _, err := allocator.Allocate(pinned, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("pinned allocation on stale-held device error = %v, want stale claim error", err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate while stale claim blocks device: %v", violations)
	}
	released, ok := allocator.Release("claim-1")
	if !ok || released.State != ClaimReleased {
		t.Fatalf("Release(stale) = %+v, %v; want released", released, ok)
	}
	next, err := allocator.Allocate(testClaim("claim-2"), 1000)
	if err != nil {
		t.Fatalf("allocate after releasing stale claim: %v", err)
	}
	if next.DeviceID != "device-a" || next.PoolID != "pool-a" || next.Generation != 2 || next.State != ClaimAllocated {
		t.Fatalf("allocation after stale release = %+v, want device-a at generation 2", next)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after stale release: %v", violations)
	}
}

func TestReplacePoolStaleClaimBlocksPinnedAllocationAndKeepsOtherDevices(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"), testDevice("device-b", "node-a"))
	first, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != "device-a" {
		t.Fatalf("initial device = %q, want device-a", first.DeviceID)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-a", "node-a"), testDevice("device-b", "node-a"))); err != nil {
		t.Fatal(err)
	}
	pinnedStale := testClaim("claim-2")
	pinnedStale.DeviceID = "device-a"
	pinnedStale.PoolID = "pool-a"
	pinnedStale.Generation = 2
	if _, err := allocator.Allocate(pinnedStale, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("pinned allocation on stale-held device error = %v, want stale claim error", err)
	}
	if _, ok := allocator.Get("claim-2"); ok {
		t.Fatal("rejected pinned allocation left a claim record")
	}
	next, err := allocator.Allocate(testClaim("claim-2"), 1000)
	if err != nil {
		t.Fatalf("allocation on the other device: %v", err)
	}
	if next.DeviceID != "device-b" || next.Generation != 2 || next.State != ClaimAllocated {
		t.Fatalf("allocation = %+v, want free device-b at generation 2", next)
	}
	if claim, ok := allocator.Get("claim-1"); !ok || claim.State != ClaimStale || claim.DeviceID != "device-a" {
		t.Fatalf("stale claim changed after allocating another device: %+v, %v", claim, ok)
	}
	blocked := testClaim("claim-3")
	blocked.DeviceID = "device-a"
	blocked.PoolID = "pool-a"
	blocked.Generation = 2
	if _, err := allocator.Allocate(blocked, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("second pinned allocation on stale-held device error = %v, want stale claim error", err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate: %v", violations)
	}
}

func TestReplacePoolStaleClaimSameClaimRepinAllowed(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-a", "node-a"))); err != nil {
		t.Fatal(err)
	}
	// An unpinned replay of the stale claim UID stays rejected.
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("unpinned stale replay error = %v, want stale", err)
	}
	// Another claim cannot take the device while the original claim is stale.
	other := testClaim("claim-2")
	other.DeviceID = "device-a"
	other.PoolID = "pool-a"
	other.Generation = 2
	if _, err := allocator.Allocate(other, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("other claim pinned stale device error = %v, want stale claim error", err)
	}
	// The same claim UID may replace its stale record with a complete pin at
	// the newer generation.
	pinned := testClaim("claim-1")
	pinned.DeviceID = "device-a"
	pinned.PoolID = "pool-a"
	pinned.Generation = 2
	got, err := allocator.Allocate(pinned, 1000)
	if err != nil {
		t.Fatalf("same-claim re-pin after pool replacement: %v", err)
	}
	if got.State != ClaimAllocated || got.DeviceID != "device-a" || got.Generation != 2 {
		t.Fatalf("same-claim re-pin = %+v, want allocated device-a at generation 2", got)
	}
	// The re-pinned active claim blocks other claims again.
	third := testClaim("claim-3")
	third.DeviceID = "device-a"
	third.PoolID = "pool-a"
	third.Generation = 2
	if _, err := allocator.Allocate(third, 1000); err == nil {
		t.Fatal("unrelated claim was allocated a device re-pinned by its original claim")
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after same-claim re-pin: %v", violations)
	}
}

func TestReplacePoolMultipleStaleClaimsBlockIndependently(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"), testDevice("device-b", "node-a"))
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := allocator.Allocate(testClaim("claim-2"), 1000); err != nil {
		t.Fatal(err)
	}
	stale, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, testDevice("device-a", "node-a"), testDevice("device-b", "node-a")))
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 2 || stale[0].UID != "claim-1" || stale[1].UID != "claim-2" {
		t.Fatalf("stale claims = %+v, want claim-1 and claim-2", stale)
	}
	if _, err := allocator.Allocate(testClaim("claim-3"), 1000); err == nil {
		t.Fatal("new claim was allocated while two stale claims still held both devices")
	}
	pinnedA := testClaim("claim-3")
	pinnedA.DeviceID = "device-a"
	pinnedA.PoolID = "pool-a"
	pinnedA.Generation = 2
	if _, err := allocator.Allocate(pinnedA, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("pinned device-a error = %v, want stale", err)
	}
	pinnedB := testClaim("claim-3")
	pinnedB.DeviceID = "device-b"
	pinnedB.PoolID = "pool-a"
	pinnedB.Generation = 2
	if _, err := allocator.Allocate(pinnedB, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("pinned device-b error = %v, want stale", err)
	}
	// Re-pinning claim-1 to device-b must not bypass claim-2's stale hold or
	// overwrite claim-1's original stale record.
	repinOther := testClaim("claim-1")
	repinOther.DeviceID = "device-b"
	repinOther.PoolID = "pool-a"
	repinOther.Generation = 2
	if _, err := allocator.Allocate(repinOther, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("same-claim re-pin onto another stale device error = %v, want stale", err)
	}
	if claim, ok := allocator.Get("claim-1"); !ok || claim.State != ClaimStale || claim.DeviceID != "device-a" {
		t.Fatalf("claim-1 stale record changed after rejected re-pin: %+v, %v", claim, ok)
	}
	if _, ok := allocator.Release("claim-1"); !ok {
		t.Fatal("Release(claim-1) failed")
	}
	next, err := allocator.Allocate(testClaim("claim-4"), 1000)
	if err != nil {
		t.Fatalf("allocation after releasing only one stale claim: %v", err)
	}
	if next.DeviceID != "device-a" || next.Generation != 2 {
		t.Fatalf("allocation after partial release = %+v, want device-a at generation 2", next)
	}
	if claim, ok := allocator.Get("claim-2"); !ok || claim.State != ClaimStale || claim.DeviceID != "device-b" {
		t.Fatalf("second stale claim changed after partial release: %+v, %v", claim, ok)
	}
	stillPinnedB := testClaim("claim-5")
	stillPinnedB.DeviceID = "device-b"
	stillPinnedB.PoolID = "pool-a"
	stillPinnedB.Generation = 2
	if _, err := allocator.Allocate(stillPinnedB, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("pinned device-b after partial release error = %v, want stale", err)
	}
	if _, ok := allocator.Get("claim-5"); ok {
		t.Fatal("rejected pinned allocation left a claim record")
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after partial release: %v", violations)
	}
	if _, ok := allocator.Release("claim-2"); !ok {
		t.Fatal("Release(claim-2) failed")
	}
	reused, err := allocator.Allocate(stillPinnedB, 1000)
	if err != nil {
		t.Fatalf("pinned allocation after releasing both stale claims: %v", err)
	}
	if reused.DeviceID != "device-b" || reused.Generation != 2 || reused.State != ClaimAllocated {
		t.Fatalf("reused allocation = %+v, want device-b at generation 2", reused)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after full release: %v", violations)
	}
}

func TestReplacePoolStaleClaimBlocksExactPartitionDeviceOnly(t *testing.T) {
	part0 := testDevice("gpu-0-part-0", "node-a")
	part0.PartitionID = "part-0"
	part0.Card.ID = "node-a/card-0"
	part1 := testDevice("gpu-0-part-1", "node-a")
	part1.PartitionID = "part-1"
	part1.Card.ID = "node-a/card-0"
	allocator := newTestAllocator(t, part1, part0)
	first, err := allocator.Allocate(testClaim("claim-1"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID != "gpu-0-part-0" {
		t.Fatalf("initial device = %q, want gpu-0-part-0", first.DeviceID)
	}
	if _, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-a", 2, part0, part1)); err != nil {
		t.Fatal(err)
	}
	next, err := allocator.Allocate(testClaim("claim-2"), 1000)
	if err != nil {
		t.Fatalf("allocation on the sibling partition: %v", err)
	}
	if next.DeviceID != "gpu-0-part-1" || next.Generation != 2 {
		t.Fatalf("sibling partition allocation = %+v, want gpu-0-part-1 at generation 2", next)
	}
	pinnedBlocked := testClaim("claim-3")
	pinnedBlocked.DeviceID = "gpu-0-part-0"
	pinnedBlocked.PoolID = "pool-a"
	pinnedBlocked.Generation = 2
	if _, err := allocator.Allocate(pinnedBlocked, 1000); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("pinned stale partition error = %v, want stale", err)
	}
	if _, ok := allocator.Release("claim-1"); !ok {
		t.Fatal("Release(stale partition claim) failed")
	}
	reused, err := allocator.Allocate(pinnedBlocked, 1000)
	if err != nil {
		t.Fatalf("pinned partition after release: %v", err)
	}
	if reused.DeviceID != "gpu-0-part-0" || reused.Generation != 2 {
		t.Fatalf("reused partition = %+v, want gpu-0-part-0 at generation 2", reused)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after partition reuse: %v", violations)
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
