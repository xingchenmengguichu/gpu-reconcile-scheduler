package directory

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestBindAndRelease(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}})
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}

	d.Bind("card-0", pod)
	card, ok := d.Card("card-0")
	if !ok {
		t.Fatal("card not found")
	}
	if card.DeclaredFreeMiB != 7168 || card.MeasuredFreeMiB != 7168 || card.MeasuredUsedMiB != 1024 || card.UsedSlices != 1 {
		t.Fatalf("unexpected state after bind: %+v", card)
	}

	d.Release("card-0", pod)
	card, _ = d.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 || card.MeasuredUsedMiB != 0 || card.UsedSlices != 0 {
		t.Fatalf("unexpected state after release: %+v", card)
	}
}

func TestSensitiveUsedTracksBindAndRelease(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 8, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}})
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024, Sensitive: true}

	d.Bind("card-0", pod)
	card, _ := d.Card("card-0")
	if card.SensitiveUsedMiB != 1024 {
		t.Fatalf("sensitive used after bind = %d, want 1024", card.SensitiveUsedMiB)
	}

	d.Release("card-0", pod)
	card, _ = d.Card("card-0")
	if card.SensitiveUsedMiB != 0 {
		t.Fatalf("sensitive used after release = %d, want 0", card.SensitiveUsedMiB)
	}
}

func TestTryBindRejectsOvercommit(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}})
	if _, ok := d.TryBind("card-0", model.Pod{Slices: 5, MemoryMiB: 1024}); ok {
		t.Fatal("over-slice bind should fail")
	}
	if _, ok := d.TryBind("card-0", model.Pod{Slices: 1, MemoryMiB: 9000}); ok {
		t.Fatal("over-memory bind should fail")
	}
	if _, ok := d.TryBind("card-0", model.Pod{Slices: -1, MemoryMiB: 1024}); ok {
		t.Fatal("negative bind should fail")
	}
	card, _ := d.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("failed bind mutated the card: %+v", card)
	}
}

func TestTryBindHonorsMeasuredFree(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 1024,
	}})
	if _, ok := d.TryBind("card-0", model.Pod{Slices: 1, MemoryMiB: 2048}); ok {
		t.Fatal("bind should fail when measured free memory is short")
	}
}

func TestMeasuredGap(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096,
	}})
	d.SetTime(1234)
	d.SetMeasured("card-0", 3584, 4608)
	card, _ := d.Card("card-0")
	if card.MeasuredFreeMiB != 3584 || card.MeasuredUsedMiB != 4608 {
		t.Fatalf("measured view not updated: %+v", card)
	}
	if card.MeasuredAtMillis != 1234 {
		t.Fatalf("measured timestamp = %d, want 1234", card.MeasuredAtMillis)
	}
	if card.GapMiB() != 4608 {
		t.Fatalf("gap = %d, want 4608", card.GapMiB())
	}
}

func TestStale(t *testing.T) {
	d := New([]model.Card{{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}})
	d.SetStale("card-0", true)
	card, _ := d.Card("card-0")
	if !card.Stale {
		t.Fatal("card should be stale")
	}
}

func TestSnapshotSorted(t *testing.T) {
	d := New([]model.Card{
		{ID: "card-b", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		{ID: "card-a", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
	})
	snap := d.Snapshot()
	if len(snap.Cards) != 2 || snap.Cards[0].ID != "card-a" || snap.Cards[1].ID != "card-b" {
		t.Fatalf("snapshot is not sorted: %+v", snap.Cards)
	}
}
