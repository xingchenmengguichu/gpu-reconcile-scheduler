package driver

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublisherRefusesChangesWithPreparedClaims(t *testing.T) {
	sink := &fakeSink{}
	allocator := testAllocator(t)
	initial := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
	if err := initial.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
	if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}); err != nil {
		t.Fatal(err)
	}
	sliceName := SliceName(testDriver, testNode)

	// A changed device set must not bump the generation or touch the slice
	// while a prepared claim is still recorded.
	changed := NewPublisher(testDriver, testNode, 3, 8192, allocator, sink, slog.Default())
	changed.SetPreparedState(store)
	err := changed.Publish(context.Background())
	if err == nil || !strings.Contains(err.Error(), "prepared claim") {
		t.Fatalf("Publish with prepared claim error = %v, want refusal", err)
	}
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 1 {
		t.Fatalf("generation after refused publish = %d, want 1", got)
	}
	if got := len(sink.slices[sliceName].Spec.Devices); got != 2 {
		t.Fatalf("published devices after refused publish = %d, want 2", got)
	}
	if pool, _ := allocator.Pool(testNode); pool.Generation != 1 || len(pool.Devices) != 2 {
		t.Fatalf("allocator pool after refused publish = %+v, want generation 1 with 2 devices", pool)
	}
	if entries, err := store.Load(); err != nil || len(entries) != 1 {
		t.Fatalf("prepared state after refused publish = %+v, err=%v", entries, err)
	}

	// Refresh also refuses while prepared claims exist.
	if err := changed.Refresh(context.Background()); err == nil || !strings.Contains(err.Error(), "prepared claim") {
		t.Fatalf("Refresh with prepared claim error = %v, want refusal", err)
	}
	if pool, _ := allocator.Pool(testNode); pool.Generation != 1 {
		t.Fatalf("generation after refused refresh = %d, want 1", pool.Generation)
	}

	// Once the old claim is unprepare-recorded, the device-set change proceeds.
	if err := store.RemoveClaim("uid-1"); err != nil {
		t.Fatal(err)
	}
	if err := changed.Publish(context.Background()); err != nil {
		t.Fatalf("Publish after clearing prepared state: %v", err)
	}
	if got := sink.slices[sliceName].Spec.Pool.Generation; got != 2 {
		t.Fatalf("generation after device-set change = %d, want 2", got)
	}
	if got := len(sink.slices[sliceName].Spec.Devices); got != 3 {
		t.Fatalf("devices after device-set change = %d, want 3", got)
	}
	if pool, _ := allocator.Pool(testNode); pool.Generation != 2 || len(pool.Devices) != 3 {
		t.Fatalf("allocator pool after device-set change = %+v", pool)
	}
}

func TestPublisherPreparedStateFailClosedCases(t *testing.T) {
	sliceName := SliceName(testDriver, testNode)
	t.Run("missing slice rebuilds at recorded generation", func(t *testing.T) {
		sink := &fakeSink{}
		allocator := testAllocator(t)
		store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
		if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}); err != nil {
			t.Fatal(err)
		}
		publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
		publisher.SetPreparedState(store)
		if err := publisher.Publish(context.Background()); err != nil {
			t.Fatalf("Publish with missing slice: %v", err)
		}
		rebuilt := sink.slices[sliceName]
		if rebuilt == nil || rebuilt.Spec.Pool.Generation != 1 || len(rebuilt.Spec.Devices) != 2 {
			t.Fatalf("rebuilt slice = %+v, want generation 1 with 2 devices", rebuilt)
		}
		if entries, loadErr := store.Load(); loadErr != nil || len(entries) != 1 {
			t.Fatalf("state entries = %+v, err=%v; want preserved", entries, loadErr)
		}
	})

	t.Run("missing slice with device-set mismatch refuses", func(t *testing.T) {
		sink := &fakeSink{}
		allocator := testAllocator(t)
		store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
		if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-1", Generation: 1}); err != nil {
			t.Fatal(err)
		}
		publisher := NewPublisher(testDriver, testNode, 1, 8192, allocator, sink, slog.Default())
		publisher.SetPreparedState(store)
		err := publisher.Publish(context.Background())
		if err == nil || !strings.Contains(err.Error(), "not in the desired device set") {
			t.Fatalf("Publish with missing slice and reduced device set error = %v, want refusal", err)
		}
		if sink.slices != nil && len(sink.slices) != 0 {
			t.Fatalf("Publish created slice despite mismatched device set: %+v", sink.slices)
		}
	})

	t.Run("missing slice with mixed generations refuses", func(t *testing.T) {
		sink := &fakeSink{}
		allocator := testAllocator(t)
		store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
		for _, entry := range []StateEntry{
			{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1},
			{ClaimUID: "uid-2", PodUID: "pod-2", Pool: testNode, Device: "gpu-1", Generation: 2},
		} {
			if err := store.Add(entry); err != nil {
				t.Fatal(err)
			}
		}
		publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
		publisher.SetPreparedState(store)
		err := publisher.Publish(context.Background())
		if err == nil || !strings.Contains(err.Error(), "span generations") {
			t.Fatalf("Publish with mixed prepared generations error = %v, want refusal", err)
		}
		if sink.slices != nil && len(sink.slices) != 0 {
			t.Fatalf("Publish created slice despite mixed generations: %+v", sink.slices)
		}
	})

	t.Run("missing slice adopts recorded higher generation", func(t *testing.T) {
		sink := &fakeSink{}
		allocator := testAllocatorAt(t, 1)
		store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
		if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 5}); err != nil {
			t.Fatal(err)
		}
		publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
		publisher.SetPreparedState(store)
		if err := publisher.Publish(context.Background()); err != nil {
			t.Fatalf("Publish rebuilding recorded generation: %v", err)
		}
		if got := sink.slices[sliceName].Spec.Pool.Generation; got != 5 {
			t.Fatalf("rebuilt slice generation = %d, want 5", got)
		}
		if pool, _ := allocator.Pool(testNode); pool.Generation != 5 {
			t.Fatalf("allocator generation = %d, want 5", pool.Generation)
		}
	})

	t.Run("generation mismatch", func(t *testing.T) {
		sink := &fakeSink{}
		allocator := testAllocatorAt(t, 3)
		publisher := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
		if err := publisher.Publish(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Stored slice is at generation 2 while the allocator starts at 3.
		sink.slices[sliceName].Spec.Pool.Generation = 2
		store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
		if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 1}); err != nil {
			t.Fatal(err)
		}
		restarted := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
		restarted.SetPreparedState(store)
		err := restarted.Publish(context.Background())
		if err == nil || !strings.Contains(err.Error(), "generation") {
			t.Fatalf("Publish with mismatched prepared generation error = %v, want refusal", err)
		}
		if got := sink.slices[sliceName].Spec.Pool.Generation; got != 2 {
			t.Fatalf("stored slice generation mutated to %d, want 2", got)
		}
		if pool, _ := allocator.Pool(testNode); pool.Generation != 3 {
			t.Fatalf("allocator generation = %d, want 3", pool.Generation)
		}
	})

	t.Run("adopt stored generation with matching prepared state", func(t *testing.T) {
		sink := &fakeSink{}
		allocator := testAllocatorAt(t, 1)
		first := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
		if err := first.Publish(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Simulate a stored slice at generation 5 and prepared claims recorded
		// against that generation after a restart.
		sink.slices[sliceName].Spec.Pool.Generation = 5
		store := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
		if err := store.Add(StateEntry{ClaimUID: "uid-1", PodUID: "pod-1", Pool: testNode, Device: "gpu-0", Generation: 5}); err != nil {
			t.Fatal(err)
		}
		restarted := NewPublisher(testDriver, testNode, 2, 8192, allocator, sink, slog.Default())
		restarted.SetPreparedState(store)
		if err := restarted.Publish(context.Background()); err != nil {
			t.Fatalf("Publish adopting stored generation: %v", err)
		}
		if got := sink.slices[sliceName].Spec.Pool.Generation; got != 5 {
			t.Fatalf("generation = %d, want 5", got)
		}
		if pool, _ := allocator.Pool(testNode); pool.Generation != 5 {
			t.Fatalf("allocator generation = %d, want 5", pool.Generation)
		}
		if entries, err := store.Load(); err != nil || len(entries) != 1 {
			t.Fatalf("prepared state after publish = %+v, err=%v", entries, err)
		}
	})
}
