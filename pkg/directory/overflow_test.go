package directory

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestTryBindRejectsOverflowingInvalidCardCounters(t *testing.T) {
	max := int64(math.MaxInt64)
	cases := []struct {
		name string
		card model.Card
		pod  model.Pod
	}{
		{
			name: "measured used overflow",
			card: model.Card{
				ID: "card-0", SliceCount: 1, UsedSlices: 0,
				MemoryMiB: max, DeclaredFreeMiB: max, MeasuredFreeMiB: max, MeasuredUsedMiB: max,
			},
			pod: model.Pod{ID: "pod-0", Slices: 0, MemoryMiB: max},
		},
		{
			name: "sensitive used overflow",
			card: model.Card{
				ID: "card-0", SliceCount: 1, UsedSlices: 0,
				MemoryMiB: max, DeclaredFreeMiB: max, MeasuredFreeMiB: max,
				MeasuredUsedMiB: 0, SensitiveUsedMiB: max,
			},
			pod: model.Pod{ID: "pod-0", Slices: 0, MemoryMiB: max, Sensitive: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := New([]model.Card{tc.card})
			got, ok := d.TryBind("card-0", tc.pod)
			if ok {
				t.Fatalf("TryBind accepted an overflowing card: %+v", got)
			}
			card, _ := d.Card("card-0")
			if card != tc.card {
				t.Fatalf("failed TryBind mutated card: got %+v, want %+v", card, tc.card)
			}
		})
	}
}

func TestTryBindAndReleaseExtremeValidCapacity(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	maxInt64 := int64(math.MaxInt64)
	card := model.Card{
		ID: "card-0", SliceCount: maxInt, UsedSlices: 0,
		MemoryMiB: maxInt64, DeclaredFreeMiB: maxInt64,
		MeasuredFreeMiB: maxInt64, MeasuredUsedMiB: 0,
	}
	d := New([]model.Card{card})
	pod := model.Pod{ID: "pod-0", Slices: maxInt, MemoryMiB: maxInt64, Sensitive: true}
	bound, ok := d.TryBind("card-0", pod)
	if !ok {
		t.Fatal("valid extreme bind failed")
	}
	if bound.UsedSlices != maxInt || bound.DeclaredFreeMiB != 0 || bound.MeasuredFreeMiB != 0 ||
		bound.MeasuredUsedMiB != maxInt64 || bound.SensitiveUsedMiB != maxInt64 {
		t.Fatalf("extreme bind counters = %+v", bound)
	}
	if got := ValidateSnapshot([]model.Card{bound}); len(got) != 0 {
		t.Fatalf("extreme bind produced invalid snapshot: %v", got)
	}
	d.Release("card-0", pod)
	released, _ := d.Card("card-0")
	if released.UsedSlices != 0 || released.DeclaredFreeMiB != maxInt64 ||
		released.MeasuredFreeMiB != maxInt64 || released.MeasuredUsedMiB != 0 || released.SensitiveUsedMiB != 0 {
		t.Fatalf("extreme release counters = %+v", released)
	}
}

func TestTryBindRejectsNegativeCardCounters(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 4, UsedSlices: -1,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}})
	if _, ok := d.TryBind("card-0", model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}); ok {
		t.Fatal("TryBind accepted a card with negative used slices")
	}
}
