package directory

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestReleaseSaturatesCapacityCounters(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		MeasuredUsedMiB: 4096, SensitiveUsedMiB: 1024,
	}})
	if _, ok := d.TryBind("card-0", model.Pod{
		ID: "pod-0", Slices: 4, MemoryMiB: math.MaxInt64, Sensitive: true,
	}); ok {
		t.Fatal("cannot bind an oversized pod")
	}
	// Release an extreme pod that was never bound: every counter must stay
	// inside the card capacity.
	d.Release("card-0", model.Pod{ID: "ghost", Slices: math.MaxInt, MemoryMiB: math.MaxInt64, Sensitive: true})
	card, _ := d.Card("card-0")
	if card.DeclaredFreeMiB != 8192 || card.MeasuredFreeMiB != 8192 {
		t.Fatalf("free memory left valid bounds: %+v", card)
	}
	if card.MeasuredUsedMiB != 0 || card.UsedSlices != 0 || card.SensitiveUsedMiB != 0 {
		t.Fatalf("used counters left valid bounds: %+v", card)
	}
	if violations := ValidateSnapshot(d.Snapshot().Cards); len(violations) != 0 {
		t.Fatalf("released card is invalid: %v", violations)
	}
}

// ValidateSnapshot is a small local invariant helper so the test does not need
// another package to notice out-of-range capacity counters.
func ValidateSnapshot(cards []model.Card) []string {
	var violations []string
	for _, c := range cards {
		if c.UsedSlices < 0 || c.UsedSlices > c.SliceCount {
			violations = append(violations, "used slices out of range")
		}
		if c.DeclaredFreeMiB < 0 || c.DeclaredFreeMiB > c.MemoryMiB || c.MeasuredFreeMiB < 0 || c.MeasuredFreeMiB > c.MemoryMiB {
			violations = append(violations, "free memory out of range")
		}
		if c.MeasuredUsedMiB < 0 || c.MeasuredUsedMiB > c.MemoryMiB || c.SensitiveUsedMiB < 0 || c.SensitiveUsedMiB > c.MeasuredUsedMiB {
			violations = append(violations, "used memory out of range")
		}
		if !model.ValidMemorySplit(c.MemoryMiB, c.MeasuredFreeMiB, c.MeasuredUsedMiB) {
			violations = append(violations, "measured split invalid")
		}
	}
	return violations
}

func TestReleaseClampsNegativePodRequest(t *testing.T) {
	d := New([]model.Card{{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 7168, MeasuredFreeMiB: 7168, MeasuredUsedMiB: 1024,
	}})
	d.Release("card-0", model.Pod{ID: "negative", Slices: -3, MemoryMiB: -2048})
	card, _ := d.Card("card-0")
	if card.UsedSlices != 0 || card.DeclaredFreeMiB != 7168 || card.MeasuredFreeMiB != 7168 || card.MeasuredUsedMiB != 1024 {
		t.Fatalf("negative release mutated counters: %+v", card)
	}
}
