package ledger

import (
	"math"
	"testing"
)

func TestDeviationMatchesDefinition(t *testing.T) {
	cases := []struct {
		targets []float64
		demand  []int
		slots   int
	}{
		{[]float64{50, 30, 20}, []int{100, 100, 100}, 30},
		{[]float64{40, 40, 20}, []int{10, 40, 25}, 12},
		{[]float64{100}, []int{5}, 50},
	}
	for _, tc := range cases {
		l := New(tc.targets, true)
		round := l.Allocate(tc.demand, tc.slots)
		allocated := 0
		for _, count := range round {
			allocated += count
		}
		if allocated > tc.slots {
			t.Fatalf("allocated %d > slots %d", allocated, tc.slots)
		}
		shares := l.Shares()
		want := 0.0
		for i, share := range shares {
			if diff := math.Abs(share - tc.targets[i]); diff > want {
				want = diff
			}
		}
		if got := l.Deviation(); math.Abs(got-want) > 1e-9 {
			t.Fatalf("deviation = %v, want %v", got, want)
		}
		if l.totalCount > 0 {
			sum := 0.0
			for _, share := range shares {
				sum += share
			}
			if math.Abs(sum-100) > 1e-9 {
				t.Fatalf("shares sum = %v, want 100", sum)
			}
		}
	}
}
