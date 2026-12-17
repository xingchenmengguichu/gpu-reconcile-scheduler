package dra

import (
	"strings"
	"testing"
)

func TestAllocateReplayRejectsChangedPodAndGeneration(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	original := testClaim("claim-1")
	if _, err := allocator.Allocate(original, 1000); err != nil {
		t.Fatal(err)
	}
	changedPod := original
	changedPod.PodUID = "pod-other"
	if _, err := allocator.Allocate(changedPod, 1000); err == nil || !strings.Contains(err.Error(), "pod") {
		t.Fatalf("changed pod replay error = %v, want pod mismatch", err)
	}
	changedGeneration := original
	changedGeneration.Generation = 2
	if _, err := allocator.Allocate(changedGeneration, 1000); err == nil || !strings.Contains(err.Error(), "generation") {
		t.Fatalf("changed generation replay error = %v, want generation mismatch", err)
	}
	if replay, err := allocator.Allocate(original, 1000); err != nil || replay.DeviceID != "device-a" {
		t.Fatalf("identical replay = %+v, err=%v", replay, err)
	}
	if violations := allocator.Validate(); len(violations) != 0 {
		t.Fatalf("validate after rejected replays: %v", violations)
	}
}

func TestReplacePoolRejectsNodeChange(t *testing.T) {
	allocator := newTestAllocator(t, testDevice("device-a", "node-a"))
	if _, err := allocator.Allocate(testClaim("claim-1"), 1000); err != nil {
		t.Fatal(err)
	}
	_, err := allocator.ReplacePool("pool-a", testPool("pool-a", "node-b", 2, testDevice("device-b", "node-b")))
	if err == nil || !strings.Contains(err.Error(), "node") {
		t.Fatalf("node-changing ReplacePool error = %v, want node mismatch", err)
	}
	pool, ok := allocator.Pool("pool-a")
	if !ok || pool.Node != "node-a" || pool.Generation != 1 || len(pool.Devices) != 1 || pool.Devices[0].ID != "device-a" {
		t.Fatalf("pool changed after rejected replacement: %+v, ok=%v", pool, ok)
	}
	if claim, ok := allocator.Get("claim-1"); !ok || claim.State != ClaimAllocated {
		t.Fatalf("claim changed after rejected replacement: %+v, ok=%v", claim, ok)
	}
}
