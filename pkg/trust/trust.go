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
	"fmt"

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
	ReasonSelfReportExceeds     = "self_report_exceeds_measured"
)

// Config controls the consistency check. Zero values disable the age/now
// checks but not the structural checks.
type Config struct {
	ToleranceMiB int64
	MaxAgeMillis int64
	NowMillis    int64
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
	tol := c.ToleranceMiB
	if tol < 0 {
		tol = 0
	}
	verdict := Verdict{OK: true}
	fail := func(reason, detail string) {
		verdict.OK = false
		verdict.add(reason, detail)
	}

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

	if diff := abs64(card.MeasuredFreeMiB + card.MeasuredUsedMiB - card.MemoryMiB); diff > tol {
		fail(ReasonMemorySumMismatch, fmt.Sprintf("measured free + used differs from capacity by %d MiB", diff))
	}
	if card.SensitiveUsedMiB > card.MeasuredUsedMiB+tol {
		fail(ReasonSensitiveExceedsUsed, fmt.Sprintf("sensitive used %d exceeds measured used %d", card.SensitiveUsedMiB, card.MeasuredUsedMiB))
	}

	declaredUsed := card.MemoryMiB - card.DeclaredFreeMiB
	leaseSum := int64(0)
	for _, lease := range sample.Leases {
		if lease.Placement.CardID != card.ID {
			continue
		}
		if lease.State == model.LeaseActive || lease.State == model.LeasePending {
			leaseSum += lease.MemoryMiB
		}
	}
	if diff := abs64(declaredUsed - leaseSum); diff > tol {
		fail(ReasonDeclaredLeaseMismatch, fmt.Sprintf("declared used %d differs from live lease memory %d by %d MiB", declaredUsed, leaseSum, diff))
	}

	if sample.ReportedUsedMiB >= 0 {
		if sample.ReportedUsedMiB > card.MeasuredUsedMiB+tol {
			fail(ReasonSelfReportExceeds, fmt.Sprintf("self-report %d exceeds measured used %d", sample.ReportedUsedMiB, card.MeasuredUsedMiB))
		}
	}
	return verdict
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
