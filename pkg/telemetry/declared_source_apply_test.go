package telemetry

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestApplyDeclaredSourceStaticCapacity(t *testing.T) {
	snapshot := Snapshot{Cards: []Card{{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, FreeMiB: 8192, UsedMiB: 0, SampledAtMillis: 1000,
	}}}
	if err := ApplyDeclaredSource(&snapshot, model.DeclaredSourceStaticCapacity); err != nil {
		t.Fatalf("ApplyDeclaredSource: %v", err)
	}
	card := snapshot.Cards[0]
	if card.DeclaredSource != model.DeclaredSourceStaticCapacity {
		t.Fatalf("declared source = %q", card.DeclaredSource)
	}
	if card.DeclaredFreeMiB == nil || *card.DeclaredFreeMiB != 8192 {
		t.Fatalf("declared free = %v, want 8192", card.DeclaredFreeMiB)
	}
	if card.DeclaredSampledAtMillis != 0 || card.AllocatorID != "" {
		t.Fatalf("static source leaked allocator metadata: %+v", card)
	}
}

func TestApplyDeclaredSourceAllocatorRequiresMetadata(t *testing.T) {
	snapshot := Snapshot{Cards: []Card{{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, FreeMiB: 8192, UsedMiB: 0, SampledAtMillis: 1000,
	}}}
	if err := ApplyDeclaredSource(&snapshot, model.DeclaredSourceAllocator); err == nil {
		t.Fatal("allocator source accepted missing identity and declared-free")
	}

	free := int64(4096)
	snapshot = Snapshot{Cards: []Card{{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, FreeMiB: 8192, UsedMiB: 0, SampledAtMillis: 1000,
		DeclaredFreeMiB: &free, AllocatorID: "alloc-a",
		AllocatorEpoch: 1, AllocatorSequence: 2, DeclaredSampledAtMillis: 1000,
	}}}
	if err := ApplyDeclaredSource(&snapshot, model.DeclaredSourceAllocator); err != nil {
		t.Fatalf("ApplyDeclaredSource allocator: %v", err)
	}
}

func TestApplyDeclaredSourceRejectsConflict(t *testing.T) {
	snapshot := Snapshot{Cards: []Card{{
		ID: "node-a/card-0", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, FreeMiB: 8192, UsedMiB: 0, SampledAtMillis: 1000,
		DeclaredSource: model.DeclaredSourceAllocator,
	}}}
	if err := ApplyDeclaredSource(&snapshot, model.DeclaredSourceStaticCapacity); err == nil {
		t.Fatal("conflicting declared source accepted")
	}
	if err := ApplyDeclaredSource(&snapshot, "unknown"); err == nil {
		t.Fatal("unknown declared source accepted")
	}
}
