package model

import (
	"math"
	"testing"
)

func TestCardGapAndFreeSlicesExtremeNonNegativeValues(t *testing.T) {
	max := int64(math.MaxInt64)
	overstated := Card{DeclaredFreeMiB: max, MeasuredFreeMiB: 0}
	if got := overstated.GapMiB(); got != max {
		t.Fatalf("max declared gap = %d, want %d", got, max)
	}
	understated := Card{DeclaredFreeMiB: 0, MeasuredFreeMiB: max}
	if got := understated.GapMiB(); got != -max {
		t.Fatalf("min declared gap = %d, want %d", got, -max)
	}
	maxInt := int(^uint(0) >> 1)
	full := Card{SliceCount: maxInt, UsedSlices: 0}
	if got := full.FreeSlices(); got != maxInt {
		t.Fatalf("free slices = %d, want %d", got, maxInt)
	}
	if ValidMemorySplit(max, max, max) {
		t.Fatal("ValidMemorySplit accepted an overflowing free+used split")
	}
	if !ValidMemorySplit(max, max, 0) || !ValidMemorySplit(max, 0, max) {
		t.Fatal("ValidMemorySplit rejected an extreme non-overflowing split")
	}
}
