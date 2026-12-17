package ledger

import (
	"math"
	"testing"
)

func TestCumulativeBeatsStaleSample(t *testing.T) {
	targets := []float64{50, 30, 20}
	demands := [][3]int{
		{10, 6, 4}, {10, 6, 4}, {0, 8, 2}, {0, 8, 2},
		{10, 0, 0}, {10, 0, 0}, {0, 6, 4}, {0, 6, 4},
		{10, 6, 4}, {0, 0, 10}, {10, 6, 4}, {10, 6, 4},
	}
	instantaneous := New(targets, false)
	cumulative := New(targets, true)
	for _, demand := range demands {
		instantaneous.Allocate(demand[:], 10)
		cumulative.Allocate(demand[:], 10)
	}
	if cumulative.Deviation() >= instantaneous.Deviation() {
		t.Fatalf("cumulative deviation = %f, instantaneous = %f; cumulative should be smaller",
			cumulative.Deviation(), instantaneous.Deviation())
	}
}

func TestSharesSumTo100(t *testing.T) {
	l := New([]float64{50, 30, 20}, true)
	l.Allocate([]int{10, 6, 4}, 10)
	total := 0.0
	for _, share := range l.Shares() {
		total += share
	}
	if math.Abs(total-100) > 1e-9 {
		t.Fatalf("shares sum = %f, want 100", total)
	}
}

func TestAllocateNoDemand(t *testing.T) {
	l := New([]float64{50, 50}, true)
	if got := l.Allocate([]int{0, 0}, 10); len(got) != 2 || got[0] != 0 || got[1] != 0 {
		t.Fatalf("unexpected allocation: %v", got)
	}
}

func TestTargetsAreCopied(t *testing.T) {
	targets := []float64{50, 50}
	l := New(targets, true)
	targets[0] = 0
	if l.targets[0] != 50 {
		t.Fatalf("targets were not copied: %v", l.targets)
	}
}

func TestAllocateRejectsWrongShape(t *testing.T) {
	l := New([]float64{50, 30, 20}, true)
	got := l.Allocate([]int{10, 6}, 10)
	if len(got) != 3 || got[0] != 0 || got[1] != 0 || got[2] != 0 {
		t.Fatalf("unexpected allocation: %v", got)
	}
	if totals := l.Totals(); totals[0] != 0 || totals[1] != 0 || totals[2] != 0 {
		t.Fatalf("ledger changed after a rejected allocation: %v", totals)
	}
}

func TestAllocateRejectsNonPositiveSlots(t *testing.T) {
	l := New([]float64{50, 50}, true)
	for _, slots := range []int{0, -1} {
		got := l.Allocate([]int{10, 10}, slots)
		if len(got) != 2 || got[0] != 0 || got[1] != 0 {
			t.Fatalf("slots=%d: unexpected allocation: %v", slots, got)
		}
	}
}

func TestValidateTargetsAcceptsWellFormedShares(t *testing.T) {
	for _, targets := range [][]float64{
		{50, 30, 20},
		{100},
		{33.333333, 33.333333, 33.333334},
		{99.9999999, 0.0000001},
	} {
		if err := ValidateTargets(targets); err != nil {
			t.Errorf("ValidateTargets(%v) = %v", targets, err)
		}
	}
}

func TestValidateTargetsRejectsInvalidShares(t *testing.T) {
	cases := map[string][]float64{
		"empty":        {},
		"negative":     {-10, 60, 50},
		"nan":          {math.NaN(), 100},
		"positive inf": {math.Inf(1), 0},
		"negative inf": {math.Inf(-1), 100},
		"sum low":      {50, 30, 19.99999},
		"sum high":     {50, 30, 20.00001},
	}
	for name, targets := range cases {
		if err := ValidateTargets(targets); err == nil {
			t.Errorf("%s: ValidateTargets(%v) accepted invalid targets", name, targets)
		}
	}
}
