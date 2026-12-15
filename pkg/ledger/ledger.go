// Package ledger allocates service against tenant targets and reports the
// deviation from those targets.
package ledger

import (
	"fmt"
	"math"
)

const targetSumTolerance = 1e-6

// ValidateTargets checks that target shares are non-empty, finite,
// non-negative, and sum to 100 within 1e-6. New does not return an error for
// compatibility; callers that accept untrusted targets should validate them
// first.
func ValidateTargets(targets []float64) error {
	if len(targets) == 0 {
		return fmt.Errorf("ledger: targets must not be empty")
	}
	sum := 0.0
	for i, target := range targets {
		if math.IsNaN(target) || math.IsInf(target, 0) {
			return fmt.Errorf("ledger: target %d is not finite", i)
		}
		if target < 0 {
			return fmt.Errorf("ledger: target %d is negative: %v", i, target)
		}
		sum += target
	}
	if math.Abs(sum-100) > targetSumTolerance {
		return fmt.Errorf("ledger: targets sum to %v, want 100", sum)
	}
	return nil
}

// Ledger is a cumulative or stale-sample allocator. The zero value is not
// usable; call New.
type Ledger struct {
	targets     []float64
	totals      []int
	sample      []int
	totalCount  int
	sampleCount int
	cumulative  bool
}

// New creates a ledger for the target shares, which are percentages that sum
// to 100. When cumulative is false, the allocator uses the previous round's
// allocations as a stale sample; when true, it updates the share after every
// allocation.
func New(targets []float64, cumulative bool) *Ledger {
	return &Ledger{
		targets:    append([]float64(nil), targets...),
		totals:     make([]int, len(targets)),
		sample:     make([]int, len(targets)),
		cumulative: cumulative,
	}
}

// Allocate distributes up to slots among the tenants that still have demand,
// choosing the tenant with the largest deficit relative to its target share.
// It returns the allocation for this round and adds it to the running totals.
// A demand slice with the wrong number of tenants, or a negative slot count,
// returns a zero allocation without changing the ledger.
func (l *Ledger) Allocate(demand []int, slots int) []int {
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

// Totals returns the allocation count per tenant.
func (l *Ledger) Totals() []int {
	return append([]int(nil), l.totals...)
}

// Shares returns the achieved share of each tenant in percent.
func (l *Ledger) Shares() []float64 {
	out := make([]float64, len(l.totals))
	if l.totalCount == 0 {
		return out
	}
	for i := range l.totals {
		out[i] = float64(l.totals[i]) * 100 / float64(l.totalCount)
	}
	return out
}

// Deviation returns the maximum absolute difference between an achieved share
// and its target, in percentage points.
func (l *Ledger) Deviation() float64 {
	shares := l.Shares()
	max := 0.0
	for i := range shares {
		d := shares[i] - l.targets[i]
		if d < 0 {
			d = -d
		}
		if d > max {
			max = d
		}
	}
	return max
}

func sum(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}
