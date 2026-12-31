// Package reconcile implements the pre-bind reconciliation gate and the
// optional sequential gap alarm.
package reconcile

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Reason codes returned by Check. They are stable strings for metrics and
// audit records.
const (
	ReasonOK                     = "ok"
	ReasonStale                  = "stale_telemetry"
	ReasonDeclaredStale          = "declared_stale"
	ReasonMeasuredShortfall      = "measured_shortfall"
	ReasonMeasuredSliceUnknown   = "measured_slice_unknown"
	ReasonMeasuredSliceInvalid   = "measured_slice_invalid"
	ReasonMeasuredSliceShortfall = "measured_slice_shortfall"
	ReasonInvalidRequest         = "invalid_request"
)

// Gate checks measured free-memory headroom and sample freshness before a
// bind. Declared slice and memory feasibility is checked separately by
// feasibility.Checker.
//
// The default gate reads measured free memory only. RequireSliceAccounting
// opts into a fail-closed measured slice check, and DeclaredMaxAgeMillis opts
// into declared-channel freshness. Disabled is an explicit operator override,
// not the default path; active entry points reject Disabled and non-positive
// max ages.
type Gate struct {
	MarginMiB              int64
	MaxAgeMillis           int64
	DeclaredMaxAgeMillis   int64
	NowMillis              int64
	RequireSliceAccounting bool
	Disabled               bool
}

// Check applies the gate in fixed order: input validation, measured
// freshness, declared provenance and freshness, measured slice accounting,
// then measured memory headroom. The first rejection wins. Measured and
// declared sample clocks are independent; neither is synthesized from the
// other or from the decision clock. Declared freshness is enforced only when
// DeclaredMaxAgeMillis is positive, and static-capacity declarations skip it.
func (g Gate) Check(pod model.Pod, card model.Card) model.Decision {
	if g.Disabled {
		return model.Decision{Admit: true, Reason: ReasonOK}
	}
	if reason := g.validateInput(pod); reason != ReasonOK {
		return reject(reason)
	}
	if reason := g.checkMeasuredFreshness(card); reason != ReasonOK {
		return reject(reason)
	}
	if reason := g.checkDeclared(card); reason != ReasonOK {
		return reject(reason)
	}
	if reason := g.checkSliceAccounting(pod, card); reason != ReasonOK {
		return reject(reason)
	}
	if reason := g.checkMemoryHeadroom(pod, card); reason != ReasonOK {
		return reject(reason)
	}
	return model.Decision{Admit: true, Reason: ReasonOK}
}

func reject(reason string) model.Decision {
	return model.Decision{Admit: false, Reason: reason}
}

// validateInput rejects negative requests, margins, and clocks. A missing
// decision clock is checked by the measured age rule instead.
func (g Gate) validateInput(pod model.Pod) string {
	if pod.Slices < 0 || pod.MemoryMiB < 0 || g.MarginMiB < 0 || g.MaxAgeMillis < 0 ||
		g.DeclaredMaxAgeMillis < 0 || g.NowMillis < 0 {
		return ReasonInvalidRequest
	}
	return ReasonOK
}

// checkMeasuredFreshness rejects a flagged, missing, stale, or future sample.
// A future sample fails whenever a positive decision clock is supplied; the
// age limit is enforced only when MaxAgeMillis is positive.
func (g Gate) checkMeasuredFreshness(card model.Card) string {
	if card.Stale {
		return ReasonStale
	}
	if g.MaxAgeMillis > 0 && g.NowMillis <= 0 {
		return ReasonStale
	}
	if g.NowMillis > 0 && card.MeasuredAtMillis > g.NowMillis {
		return ReasonStale
	}
	if g.MaxAgeMillis > 0 {
		if card.MeasuredAtMillis <= 0 || g.NowMillis-card.MeasuredAtMillis > g.MaxAgeMillis {
			return ReasonStale
		}
	}
	return ReasonOK
}

// checkDeclared validates declared-channel provenance and, when enabled,
// freshness. Static-capacity declarations skip the allocator age check.
// Allocator samples need a positive, non-future timestamp within
// DeclaredMaxAgeMillis. Provenance errors fail closed as declared_stale.
func (g Gate) checkDeclared(card model.Card) string {
	if err := model.ValidateCardDeclared(card); err != nil {
		return ReasonDeclaredStale
	}
	if g.DeclaredMaxAgeMillis > 0 && card.DeclaredSource != model.DeclaredSourceStaticCapacity {
		if g.NowMillis <= 0 || card.DeclaredSampledAtMillis <= 0 ||
			card.DeclaredSampledAtMillis > g.NowMillis ||
			g.NowMillis-card.DeclaredSampledAtMillis > g.DeclaredMaxAgeMillis {
			return ReasonDeclaredStale
		}
	}
	return ReasonOK
}

// checkSliceAccounting is opt-in. When enabled, an unknown measured slice
// channel fails closed, negative or out-of-capacity values are invalid, and a
// request that exceeds the remaining measured slices is a shortfall.
// Subtraction follows bounds validation so extreme values cannot overflow.
func (g Gate) checkSliceAccounting(pod model.Pod, card model.Card) string {
	if !g.RequireSliceAccounting {
		return ReasonOK
	}
	if !card.MeasuredSliceKnown {
		return ReasonMeasuredSliceUnknown
	}
	if card.SliceCount < 0 || card.MeasuredUsedSlices < 0 || card.MeasuredUsedSlices > card.SliceCount {
		return ReasonMeasuredSliceInvalid
	}
	if pod.Slices > card.SliceCount-card.MeasuredUsedSlices {
		return ReasonMeasuredSliceShortfall
	}
	return ReasonOK
}

// checkMemoryHeadroom compares measured free memory minus the margin against
// the request. Subtraction uses non-negative values after input validation, so
// the comparison avoids request-plus-margin overflow.
func (g Gate) checkMemoryHeadroom(pod model.Pod, card model.Card) string {
	if card.MeasuredFreeMiB-g.MarginMiB < pod.MemoryMiB {
		return ReasonMeasuredShortfall
	}
	return ReasonOK
}
