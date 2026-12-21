package ledger

import (
	"math"
	"reflect"
	"testing"
)

// referenceLedger is the original linear-scan implementation kept as a test
// oracle so the queue implementation can be checked for exact parity,
// including tie-break and float rounding behavior.
type referenceLedger struct {
	targets     []float64
	totals      []int
	sample      []int
	totalCount  int
	sampleCount int
	cumulative  bool
}

func newReference(targets []float64, cumulative bool) *referenceLedger {
	return &referenceLedger{
		targets:    append([]float64(nil), targets...),
		totals:     make([]int, len(targets)),
		sample:     make([]int, len(targets)),
		cumulative: cumulative,
	}
}

func (l *referenceLedger) allocate(demand []int, slots int) []int {
	round := make([]int, len(l.targets))
	if len(demand) != len(l.targets) || slots <= 0 {
		return round
	}
	remaining := append([]int(nil), demand...)
	for s := 0; s < slots; s++ {
		best := -1
		bestDeficit := math.Inf(-1)
		for i := range remaining {
			if remaining[i] <= 0 {
				continue
			}
			base := l.totals
			count := l.totalCount
			if !l.cumulative {
				base = l.sample
				count = l.sampleCount
			}
			share := 0.0
			if count > 0 {
				share = float64(base[i]) * 100 / float64(count)
			}
			if deficit := l.targets[i] - share; deficit > bestDeficit {
				bestDeficit = deficit
				best = i
			}
		}
		if best < 0 {
			break
		}
		remaining[best]--
		round[best]++
		l.totals[best]++
		l.totalCount++
	}
	l.sample = round
	l.sampleCount = sum(round)
	return round
}

func assertLedgersEqual(t *testing.T, got *Ledger, want *referenceLedger) {
	t.Helper()
	if !reflect.DeepEqual(got.totals, want.totals) {
		t.Fatalf("totals = %v, want %v", got.totals, want.totals)
	}
	if !reflect.DeepEqual(got.sample, want.sample) {
		t.Fatalf("sample = %v, want %v", got.sample, want.sample)
	}
	if got.totalCount != want.totalCount || got.sampleCount != want.sampleCount {
		t.Fatalf("counts = (%d,%d), want (%d,%d)", got.totalCount, got.sampleCount, want.totalCount, want.sampleCount)
	}
}

func TestAllocateMatchesReferenceEdgeCases(t *testing.T) {
	cases := []struct {
		name       string
		targets    []float64
		cumulative bool
		rounds     []struct {
			demand []int
			slots  int
		}
	}{
		{
			name: "equal targets and zero demand", targets: []float64{25, 25, 25, 25}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{0, 0, 0, 0}, 7},
				{[]int{-1, 2, 0, 1}, 4},
				{[]int{9, 9, 9, 9}, 6},
			},
		},
		{
			name: "zero shares", targets: []float64{0, 100, 0}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{5, 5, 5}, 8},
				{[]int{3, 0, 3}, 5},
			},
		},
		{
			name: "stale sample mode", targets: []float64{50, 30, 20}, cumulative: false,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{10, 6, 4}, 10},
				{[]int{0, 8, 2}, 7},
				{[]int{10, 0, 0}, 5},
			},
		},
		{
			name: "one tenant", targets: []float64{100}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{5}, 50},
				{[]int{0}, 3},
			},
		},
		{
			name: "wrong shape and slots", targets: []float64{60, 40}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{5}, 3},
				{[]int{5, 5}, 0},
				{[]int{5, 5}, -2},
				{[]int{5, 2}, 2},
			},
		},
		{
			name: "negative targets", targets: []float64{120, -20}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{5, 5}, 10},
			},
		},
		{
			name: "large targets fallback", targets: []float64{1e16, 1e16 + 2, 1e16 - 4}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{8, 9, 7}, 20},
			},
		},
		{
			name: "equal huge targets fallback", targets: []float64{1e300, 1e300}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{5, 5}, 7},
			},
		},
		{
			name: "infinite and NaN targets", targets: []float64{math.Inf(1), 10, math.Inf(-1), math.NaN(), 5}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{3, 3, 3, 3, 3}, 7},
			},
		},
		{
			name: "all ineligible", targets: []float64{math.NaN(), math.Inf(-1)}, cumulative: true,
			rounds: []struct {
				demand []int
				slots  int
			}{
				{[]int{3, 3}, 5},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := New(tc.targets, tc.cumulative)
			want := newReference(tc.targets, tc.cumulative)
			for _, round := range tc.rounds {
				gotRound := got.Allocate(round.demand, round.slots)
				wantRound := want.allocate(round.demand, round.slots)
				if !reflect.DeepEqual(gotRound, wantRound) {
					t.Fatalf("round = %v, want %v", gotRound, wantRound)
				}
				assertLedgersEqual(t, got, want)
			}
		})
	}
}

func TestAllocateHugeSlotsServesOnlyDemand(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	for _, cumulative := range []bool{true, false} {
		l := New([]float64{60, 40}, cumulative)
		got := l.Allocate([]int{1, 0}, maxInt)
		if !reflect.DeepEqual(got, []int{1, 0}) {
			t.Fatalf("cumulative=%v allocation = %v, want [1 0]", cumulative, got)
		}
		if l.totalCount != 1 || l.sampleCount != 1 || l.totals[0] != 1 || l.totals[1] != 0 {
			t.Fatalf("cumulative=%v ledger counters = totals %v total %d sample %d", cumulative, l.totals, l.totalCount, l.sampleCount)
		}
	}
}

func TestAllocateMatchesReferenceRandom(t *testing.T) {
	seed := uint64(0x9e3779b97f4a7c15)
	next := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	for _, cumulative := range []bool{true, false} {
		for trial := 0; trial < 400; trial++ {
			tenants := int(next()%10) + 1
			targets := make([]float64, tenants)
			style := next() % 5
			for i := range targets {
				switch style {
				case 0:
					targets[i] = float64(int(next() % 101))
				case 1:
					targets[i] = float64(next()%1000) / 10
				case 2:
					targets[i] = 0
				default:
					targets[i] = float64(int(next()%201)-50) / 3
				}
			}
			if style == 2 && tenants > 1 {
				for i := 1; i < tenants; i++ {
					targets[i] = targets[0]
				}
			}
			got := New(targets, cumulative)
			want := newReference(targets, cumulative)
			for round := 0; round < 6; round++ {
				demand := make([]int, tenants)
				for i := range demand {
					demand[i] = int(next()%8) - 1
				}
				slots := int(next() % 25)
				gotRound := got.Allocate(demand, slots)
				wantRound := want.allocate(demand, slots)
				if !reflect.DeepEqual(gotRound, wantRound) {
					t.Fatalf("cumulative=%v trial=%d round=%d targets=%v demand=%v slots=%d: got %v want %v",
						cumulative, trial, round, targets, demand, slots, gotRound, wantRound)
				}
				assertLedgersEqual(t, got, want)
			}
		}
	}
}

func TestAllocateMatchesReferenceHugeTargets(t *testing.T) {
	scales := []float64{1e6, 1e12, 1e16, 1e100, 1e300}
	seed := uint64(42)
	for _, scale := range scales {
		seed = seed*6364136223846793005 + 1
		base := float64(int64(seed>>33)-(int64(1)<<31)) / float64(int64(1)<<31) * scale
		targets := []float64{base, base + 1, base - 1, base, base + 100}
		demand := []int{6, 5, 7, 4, 3}
		for _, cumulative := range []bool{true, false} {
			got := New(targets, cumulative)
			want := newReference(targets, cumulative)
			gotRound := got.Allocate(demand, 20)
			wantRound := want.allocate(demand, 20)
			if !reflect.DeepEqual(gotRound, wantRound) {
				t.Fatalf("cumulative=%v scale=%g targets=%v got=%v want=%v", cumulative, scale, targets, gotRound, wantRound)
			}
			assertLedgersEqual(t, got, want)
		}
	}
}
