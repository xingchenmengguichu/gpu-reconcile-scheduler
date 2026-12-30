// Package reconcile implements the pre-bind reconciliation gate and the
// optional sequential gap alarm. The fixed gate rejects stale or future
// measured samples and measured shortfalls; callers may opt into a separate
// declared-channel freshness check without changing the default behavior.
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
// feasibility.Checker. Legacy cards have no measured slice channel and the
// gate ignores slice occupancy unless RequireSliceAccounting is explicitly
// enabled (the A3 contract limit); cards may now carry optional
// MeasuredUsedSlices/MeasuredSliceKnown fields from a provider or snapshot.
//
// MaxAgeMillis enables the measured age check; zero disables it. NowMillis is
// the scheduling cycle's clock; a sample later than NowMillis is rejected as
// stale (clock skew or a forged timestamp). A card with no measured sample
// timestamp is stale when the age check is enabled. Disabled turns the gate
// into admit-all; it exists for an explicit operator override, not for the
// default path.
//
// DeclaredMaxAgeMillis enables the opt-in declared-channel freshness check
// when positive; zero (the default) disables it and leaves all legacy gate
// results unchanged. When enabled, an allocator-sourced or legacy declared card
// must carry a positive DeclaredSampledAtMillis no later than NowMillis and no
// older than DeclaredMaxAgeMillis. A missing, future, or older declared
// timestamp is rejected with ReasonDeclaredStale. Static-capacity declarations
// are fixed capacity and are not subject to allocator freshness. Declared and
// measured timestamps are independent: neither is synthesized from the other.
// RequireSliceAccounting enables the opt-in measured-slice fail-closed check.
// When false (default), measured slice fields are ignored and legacy results
// are unchanged. When true, a card whose measured slice occupancy is unknown
// is rejected with ReasonMeasuredSliceUnknown; a negative or out-of-range
// measured value (or an unknown card carrying a nonzero measured value) is
// rejected with ReasonMeasuredSliceInvalid; and a request whose pod.Slices
// plus MeasuredUsedSlices exceeds SliceCount is rejected with
// ReasonMeasuredSliceShortfall. The comparison uses subtraction after bounds
// validation so malformed extreme values cannot overflow.
type Gate struct {
	MarginMiB              int64
	MaxAgeMillis           int64
	DeclaredMaxAgeMillis   int64
	NowMillis              int64
	RequireSliceAccounting bool
	Disabled               bool
}

// Check returns whether the measured view can satisfy the request. Gate.NowMillis
// is the decision clock used for all freshness checks; MeasuredAtMillis and
// DeclaredSampledAtMillis are independent sample clocks and are never
// synthesized from one another or from the decision clock. Declared-channel
// freshness is enforced only when DeclaredMaxAgeMillis is positive.
func (g Gate) Check(pod model.Pod, card model.Card) model.Decision {
	if g.Disabled {
		return model.Decision{Admit: true, Reason: ReasonOK}
	}
	if pod.Slices < 0 || pod.MemoryMiB < 0 || g.MarginMiB < 0 || g.MaxAgeMillis < 0 ||
		g.DeclaredMaxAgeMillis < 0 || g.NowMillis < 0 {
		return model.Decision{Admit: false, Reason: ReasonInvalidRequest}
	}
	if card.Stale {
		return model.Decision{Admit: false, Reason: ReasonStale}
	}
	if g.MaxAgeMillis > 0 && g.NowMillis <= 0 {
		return model.Decision{Admit: false, Reason: ReasonStale}
	}
	if g.NowMillis > 0 && card.MeasuredAtMillis > g.NowMillis {
		return model.Decision{Admit: false, Reason: ReasonStale}
	}
	if g.MaxAgeMillis > 0 {
		if card.MeasuredAtMillis <= 0 || g.NowMillis-card.MeasuredAtMillis > g.MaxAgeMillis {
			return model.Decision{Admit: false, Reason: ReasonStale}
		}
	}
	if err := model.ValidateCardDeclared(card); err != nil {
		return model.Decision{Admit: false, Reason: ReasonDeclaredStale}
	}
	if g.DeclaredMaxAgeMillis > 0 && card.DeclaredSource != model.DeclaredSourceStaticCapacity {
		if g.NowMillis <= 0 || card.DeclaredSampledAtMillis <= 0 ||
			card.DeclaredSampledAtMillis > g.NowMillis ||
			g.NowMillis-card.DeclaredSampledAtMillis > g.DeclaredMaxAgeMillis {
			return model.Decision{Admit: false, Reason: ReasonDeclaredStale}
		}
	}
	if g.RequireSliceAccounting {
		if !card.MeasuredSliceKnown {
			return model.Decision{Admit: false, Reason: ReasonMeasuredSliceUnknown}
		}
		if card.SliceCount < 0 || card.MeasuredUsedSlices < 0 || card.MeasuredUsedSlices > card.SliceCount {
			return model.Decision{Admit: false, Reason: ReasonMeasuredSliceInvalid}
		}
		if pod.Slices > card.SliceCount-card.MeasuredUsedSlices {
			return model.Decision{Admit: false, Reason: ReasonMeasuredSliceShortfall}
		}
	}
	if card.MeasuredFreeMiB-g.MarginMiB < pod.MemoryMiB {
		return model.Decision{Admit: false, Reason: ReasonMeasuredShortfall}
	}
	return model.Decision{Admit: true, Reason: ReasonOK}
}
