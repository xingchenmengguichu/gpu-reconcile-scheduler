package ledger

import (
	"reflect"
	"testing"
)

func TestVerifyAllocateLargeRoundsAgainstReference(t *testing.T) {
	seed := uint64(0x123456789abcdef)
	next := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	scales := []float64{0, 1, 25, 100, 1e6, 1e12}
	for trial := 0; trial < 300; trial++ {
		tenants := int(next()%16) + 1
		targets := make([]float64, tenants)
		sum := 0.0
		for i := range targets {
			targets[i] = float64(next()%1000000) / 1000000 * scales[int(next()%uint64(len(scales)))]
			sum += targets[i]
		}
		if sum > 0 && next()%2 == 0 {
			scale := 100 / sum
			for i := range targets {
				targets[i] *= scale
			}
		}
		allEqual := next()%4 == 0
		if allEqual {
			value := float64(next()%1000000) / 1000000 * scales[int(next()%uint64(len(scales)))]
			for i := range targets {
				targets[i] = value
			}
		}
		for _, cumulative := range []bool{true, false} {
			got := New(targets, cumulative)
			want := newReference(targets, cumulative)
			for round := 0; round < 4; round++ {
				demand := make([]int, tenants)
				for i := range demand {
					demand[i] = int(next() % 80)
				}
				slots := int(next()%800) + 1
				gotRound := got.Allocate(demand, slots)
				wantRound := want.allocate(demand, slots)
				if !reflect.DeepEqual(gotRound, wantRound) {
					t.Fatalf("cumulative=%v trial=%d round=%d targets=%v demand=%v slots=%d: got %v want %v",
						cumulative, trial, round, targets, demand, slots, gotRound, wantRound)
				}
				if !reflect.DeepEqual(got.totals, want.totals) || !reflect.DeepEqual(got.sample, want.sample) ||
					got.totalCount != want.totalCount || got.sampleCount != want.sampleCount {
					t.Fatalf("state mismatch cumulative=%v trial=%d round=%d totals=%v/%v total=%d/%d sample=%v/%v sampleCount=%d/%d",
						cumulative, trial, round, got.totals, want.totals, got.totalCount, want.totalCount,
						got.sample, want.sample, got.sampleCount, want.sampleCount)
				}
			}
		}
	}
}
