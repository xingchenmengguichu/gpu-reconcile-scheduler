// Package trust implements an opt-in consistency check over a card sample,
// live leases, and an optional self-reported usage channel.
//
// It is a deterministic consistency check, not an attestation system. It
// detects single-channel inconsistencies that exceed the configured tolerance.
// A colluding adversary that changes the card aggregate and the self-report
// together, or that keeps a false report inside the tolerance, is not
// detected; a low self-report relative to measured usage can be the legitimate
// declared-versus-measured gap rather than a forgery.
package trust

import (
	"errors"
	"fmt"
	"math"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Reason codes returned by Check.
const (
	ReasonOK                    = "ok"
	ReasonInvalidSample         = "invalid_sample"
	ReasonStaleSample           = "stale_sample"
	ReasonFutureSample          = "future_sample"
	ReasonSourceMismatch        = "source_mismatch"
	ReasonTimestampMismatch     = "timestamp_mismatch"
	ReasonMemorySumMismatch     = "memory_sum_mismatch"
	ReasonSensitiveExceedsUsed  = "sensitive_exceeds_used"
	ReasonDeclaredLeaseMismatch = "declared_lease_mismatch"
	ReasonSliceSumMismatch      = "slice_sum_mismatch"
	ReasonSelfReportExceeds     = "self_report_exceeds_measured"
	ReasonInvalidLease          = "invalid_lease"
	ReasonInvalidConfig         = "invalid_config"
)

// Config controls the consistency check. Zero values disable the age/now
// checks but not the structural checks. ToleranceMiB and ToleranceSlices allow
// small measurement rounding in the memory and slice conservation checks.
// Negative clock, age, or tolerance values fail closed with ReasonInvalidConfig
// instead of silently disabling a check or clamping the tolerance.
type Config struct {
	ToleranceMiB    int64
	ToleranceSlices int
	MaxAgeMillis    int64
	NowMillis       int64
}

// Sample is one card view plus optional independently sourced fields.
type Sample struct {
	Card model.Card
	// Leases are the live leases on this card; pending and active leases both
	// hold declared capacity.
	Leases []model.Lease
	// ReportedUsedMiB is an optional self-reported usage channel. A negative
	// value means "not provided"; zero is a provided zero report.
	ReportedUsedMiB int64
	// SourceCardID, when non-empty, must match Card.ID.
	SourceCardID string
	// SampleAtMillis, when positive, is the inner collection timestamp and must
	// equal Card.MeasuredAtMillis.
	SampleAtMillis int64
}

// Verdict is the result of Check.
type Verdict struct {
	OK      bool
	Reasons []string
}

// BoundaryPolicy selects which decision band owns a value exactly equal to a
// threshold. The zero value defaults to BoundaryLower.
type BoundaryPolicy string

const (
	// BoundaryLower keeps an equal value in the lower band (value <= threshold).
	BoundaryLower BoundaryPolicy = "lower"
	// BoundaryUpper puts an equal value in the upper band (value >= threshold).
	BoundaryUpper BoundaryPolicy = "upper"
)

// DecisionThresholds is a sorted, strictly increasing list of non-negative
// decision thresholds and the boundary/tie policy.
type DecisionThresholds struct {
	Values   []float64
	Boundary BoundaryPolicy
}

// ReportingDirection describes how the reported value relates to the aggregate
// channel value, independent of whether a threshold was crossed.
type ReportingDirection string

const (
	ReportingConsistent ReportingDirection = "consistent"
	ReportingOver       ReportingDirection = "over_reporting"
	ReportingUnder      ReportingDirection = "under_reporting"
)

// DecisionFlip is the result of CheckDecisionFlip.
type DecisionFlip struct {
	// Flip is true when the reported and aggregate values fall in different
	// decision bands (on opposite sides of at least one threshold).
	Flip bool
	// ReportedBand and AggregateBand are band indexes in 0..len(thresholds):
	// band 0 is below the first threshold and each threshold increments it.
	ReportedBand  int
	AggregateBand int
	Direction     ReportingDirection
	// TrustedValue is the aggregate channel value, recommended when callers
	// should fall back from the reported channel.
	TrustedValue float64
	// Fallback is true when Flip is true: callers should fall back to the
	// aggregate channel's TrustedValue instead of the reported value.
	Fallback bool
}

var (
	// ErrInvalidThresholds reports empty, non-finite, negative, or unsorted
	// thresholds, or an unknown boundary policy.
	ErrInvalidThresholds = errors.New("trust: invalid decision thresholds")
	// ErrInvalidChannelValue reports a non-finite or negative channel value.
	ErrInvalidChannelValue = errors.New("trust: invalid channel value")
)

// CheckDecisionFlip classifies caller-supplied reported and aggregate channel
// values against decision thresholds and reports whether they would cause
// opposite decisions. The aggregate/measured channel is recommended as the
// trusted value on a flip.
//
// This is a pure what-if helper, not a new default gate and not a collusion
// detector: two channels that move together, or a false value that stays inside
// the same decision band, are not detected. It is not wired to the default
// reconciliation gate. Invalid thresholds or channel values fail closed with
// an error.
func CheckDecisionFlip(reported, aggregate float64, thresholds DecisionThresholds) (DecisionFlip, error) {
	boundary := thresholds.Boundary
	if boundary == "" {
		boundary = BoundaryLower
	}
	if boundary != BoundaryLower && boundary != BoundaryUpper {
		return DecisionFlip{}, fmt.Errorf("%w: unknown boundary policy %q", ErrInvalidThresholds, boundary)
	}
	if len(thresholds.Values) == 0 {
		return DecisionFlip{}, fmt.Errorf("%w: at least one threshold is required", ErrInvalidThresholds)
	}
	for i, threshold := range thresholds.Values {
		if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold < 0 {
			return DecisionFlip{}, fmt.Errorf("%w: threshold %d is not a finite non-negative number", ErrInvalidThresholds, i)
		}
		if i > 0 && threshold <= thresholds.Values[i-1] {
			return DecisionFlip{}, fmt.Errorf("%w: thresholds must be strictly increasing at index %d", ErrInvalidThresholds, i)
		}
	}
	validateChannel := func(name string, value float64) error {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return fmt.Errorf("%w: %s must be a finite non-negative number", ErrInvalidChannelValue, name)
		}
		return nil
	}
	if err := validateChannel("reported", reported); err != nil {
		return DecisionFlip{}, err
	}
	if err := validateChannel("aggregate", aggregate); err != nil {
		return DecisionFlip{}, err
	}

	band := func(value float64) int {
		index := 0
		for _, threshold := range thresholds.Values {
			var crossed bool
			if boundary == BoundaryUpper {
				crossed = value >= threshold
			} else {
				crossed = value > threshold
			}
			if !crossed {
				break
			}
			index++
		}
		return index
	}
	reportedBand := band(reported)
	aggregateBand := band(aggregate)
	direction := ReportingConsistent
	switch {
	case reported > aggregate:
		direction = ReportingOver
	case reported < aggregate:
		direction = ReportingUnder
	}
	flip := reportedBand != aggregateBand
	return DecisionFlip{
		Flip:          flip,
		ReportedBand:  reportedBand,
		AggregateBand: aggregateBand,
		Direction:     direction,
		TrustedValue:  aggregate,
		Fallback:      flip,
	}, nil
}

func (v *Verdict) add(reason, detail string) {
	if detail == "" {
		v.Reasons = append(v.Reasons, reason)
		return
	}
	v.Reasons = append(v.Reasons, fmt.Sprintf("%s: %s", reason, detail))
}

// Check validates one sample. It fails closed: every violated invariant adds a
// reason and OK is true only when no reason was added.
func (c Config) Check(sample Sample) Verdict {
	card := sample.Card
	verdict := Verdict{OK: true}
	fail := func(reason, detail string) {
		verdict.OK = false
		verdict.add(reason, detail)
	}
	if c.NowMillis < 0 || c.MaxAgeMillis < 0 || c.ToleranceMiB < 0 || c.ToleranceSlices < 0 {
		fail(ReasonInvalidConfig, "now_ms, max_age_ms, and tolerances must be >= 0")
		return verdict
	}
	tol := c.ToleranceMiB
	sliceTol := c.ToleranceSlices

	if card.ID == "" || card.MemoryMiB <= 0 {
		fail(ReasonInvalidSample, "card id or capacity is missing")
		return verdict
	}
	if card.DeclaredFreeMiB < 0 || card.DeclaredFreeMiB > card.MemoryMiB ||
		card.MeasuredFreeMiB < 0 || card.MeasuredFreeMiB > card.MemoryMiB ||
		card.MeasuredUsedMiB < 0 || card.MeasuredUsedMiB > card.MemoryMiB ||
		card.SensitiveUsedMiB < 0 {
		fail(ReasonInvalidSample, "a memory field is out of range")
		return verdict
	}
	if card.SliceCount < 0 || card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
		fail(ReasonInvalidSample, "a slice field is out of range")
		return verdict
	}
	if card.Stale {
		fail(ReasonStaleSample, "card is marked stale")
	}
	if card.MeasuredAtMillis <= 0 {
		fail(ReasonStaleSample, "sample has no timestamp")
	}
	if c.NowMillis > 0 && card.MeasuredAtMillis > c.NowMillis {
		fail(ReasonFutureSample, "sample timestamp is after now")
	}
	if c.MaxAgeMillis > 0 && c.NowMillis > 0 && card.MeasuredAtMillis > 0 &&
		c.NowMillis-card.MeasuredAtMillis > c.MaxAgeMillis {
		fail(ReasonStaleSample, "sample is older than the max age")
	}
	if sample.SourceCardID != "" && sample.SourceCardID != card.ID {
		fail(ReasonSourceMismatch, fmt.Sprintf("source %q does not match card %q", sample.SourceCardID, card.ID))
	}
	if sample.SampleAtMillis > 0 && sample.SampleAtMillis != card.MeasuredAtMillis {
		fail(ReasonTimestampMismatch, fmt.Sprintf("inner timestamp %d does not match card timestamp %d", sample.SampleAtMillis, card.MeasuredAtMillis))
	}

	if sum, ok := addInt64(card.MeasuredFreeMiB, card.MeasuredUsedMiB); !ok {
		fail(ReasonMemorySumMismatch, "measured free + used overflows int64")
	} else if diff := absDiff(sum, card.MemoryMiB); diff > tol {
		fail(ReasonMemorySumMismatch, fmt.Sprintf("measured free + used differs from capacity by %d MiB", diff))
	}
	if exceedsBy(card.SensitiveUsedMiB, card.MeasuredUsedMiB, tol) {
		fail(ReasonSensitiveExceedsUsed, fmt.Sprintf("sensitive used %d exceeds measured used %d", card.SensitiveUsedMiB, card.MeasuredUsedMiB))
	}

	declaredUsed := card.MemoryMiB - card.DeclaredFreeMiB
	leaseSum := int64(0)
	leaseSumValid := true
	leaseSliceSum := int64(0)
	sliceSumValid := true
	seenLeases := make(map[string]struct{})
	for _, lease := range sample.Leases {
		if lease.Placement.CardID != card.ID {
			continue
		}
		if lease.State != model.LeaseActive && lease.State != model.LeasePending {
			continue
		}
		if lease.ID == "" {
			fail(ReasonInvalidLease, "live lease has no id")
			continue
		}
		if _, duplicate := seenLeases[lease.ID]; duplicate {
			fail(ReasonInvalidLease, fmt.Sprintf("duplicate live lease %q", lease.ID))
			continue
		}
		seenLeases[lease.ID] = struct{}{}
		if lease.MemoryMiB < 0 || lease.Slices < 0 {
			fail(ReasonInvalidLease, fmt.Sprintf("lease %q has negative resources", lease.ID))
			leaseSumValid = false
			sliceSumValid = false
			continue
		}
		if lease.MemoryMiB > card.MemoryMiB || lease.Slices > card.SliceCount {
			fail(ReasonInvalidLease, fmt.Sprintf("lease %q exceeds card capacity", lease.ID))
			leaseSumValid = false
			sliceSumValid = false
			continue
		}
		sum, ok := addInt64(leaseSum, lease.MemoryMiB)
		if !ok {
			fail(ReasonInvalidLease, "live lease memory sum overflows int64")
			leaseSumValid = false
			sliceSumValid = false
			continue
		}
		leaseSum = sum
		sliceSum, sliceOK := addInt64(leaseSliceSum, int64(lease.Slices))
		if !sliceOK {
			fail(ReasonInvalidLease, "live lease slice sum overflows int64")
			leaseSumValid = false
			sliceSumValid = false
			continue
		}
		leaseSliceSum = sliceSum
	}
	if leaseSumValid {
		if diff := absDiff(declaredUsed, leaseSum); diff > tol {
			fail(ReasonDeclaredLeaseMismatch, fmt.Sprintf("declared used %d differs from live lease memory %d by %d MiB", declaredUsed, leaseSum, diff))
		}
	}
	if sliceSumValid {
		if diff := absDiff(int64(card.UsedSlices), leaseSliceSum); diff > int64(sliceTol) {
			fail(ReasonSliceSumMismatch, fmt.Sprintf("used slices %d differ from live lease slices %d by %d", card.UsedSlices, leaseSliceSum, diff))
		}
	}

	if sample.ReportedUsedMiB >= 0 && exceedsBy(sample.ReportedUsedMiB, card.MeasuredUsedMiB, tol) {
		fail(ReasonSelfReportExceeds, fmt.Sprintf("self-report %d exceeds measured used %d", sample.ReportedUsedMiB, card.MeasuredUsedMiB))
	}
	return verdict
}

const (
	maxInt64 = int64(^uint64(0) >> 1)
	minInt64 = -maxInt64 - 1
)

// addInt64 returns a+b and false when the result would overflow.
func addInt64(a, b int64) (int64, bool) {
	if b > 0 && a > maxInt64-b {
		return 0, false
	}
	if b < 0 && a < minInt64-b {
		return 0, false
	}
	return a + b, true
}

// absDiff returns |a-b| for non-negative a and b without overflowing.
func absDiff(a, b int64) int64 {
	if a >= b {
		return a - b
	}
	return b - a
}

// exceedsBy reports whether a-b exceeds tol without overflowing; a, b, and
// tol are non-negative.
func exceedsBy(a, b, tol int64) bool {
	if a <= b {
		return false
	}
	return a-b > tol
}
