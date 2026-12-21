// Package reconcile implements the pre-bind reconciliation gate and the
// optional sequential gap alarm. The fixed gate rejects stale or future
// measured samples and measured shortfalls; callers may opt into a separate
// declared-channel freshness check without changing the default behavior.
package reconcile

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Reason codes returned by Check. They are stable strings for metrics and
// audit records.
const (
	ReasonOK                = "ok"
	ReasonStale             = "stale_telemetry"
	ReasonDeclaredStale     = "declared_stale"
	ReasonMeasuredShortfall = "measured_shortfall"
	ReasonInvalidRequest    = "invalid_request"
)

// Gate checks measured free-memory headroom and sample freshness before a
// bind. Declared slice and memory feasibility is checked separately by
// feasibility.Checker. There is no measured slice telemetry: the gate cannot
// observe slice occupancy that is absent from the declared UsedSlices counter,
// so a card with declared slice usage zero and adequate measured memory passes
// even if slices are occupied outside both channels (the A3 contract limit).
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
// results unchanged. When enabled, a card must carry a positive
// DeclaredSampledAtMillis no later than NowMillis and no older than
// DeclaredMaxAgeMillis. A missing, future, or older declared timestamp is
// rejected with ReasonDeclaredStale. Declared and measured timestamps are
// independent: neither is synthesized from the other.
type Gate struct {
	MarginMiB            int64
	MaxAgeMillis         int64
	DeclaredMaxAgeMillis int64
	NowMillis            int64
	Disabled             bool
}

// Check returns whether the measured view can satisfy the request.
func (g Gate) Check(pod model.Pod, card model.Card) model.Decision {
	if g.Disabled {
		return model.Decision{Admit: true, Reason: ReasonOK}
	}
	if pod.Slices < 0 || pod.MemoryMiB < 0 || g.MarginMiB < 0 {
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
	if g.DeclaredMaxAgeMillis > 0 {
		if g.NowMillis <= 0 || card.DeclaredSampledAtMillis <= 0 ||
			card.DeclaredSampledAtMillis > g.NowMillis ||
			g.NowMillis-card.DeclaredSampledAtMillis > g.DeclaredMaxAgeMillis {
			return model.Decision{Admit: false, Reason: ReasonDeclaredStale}
		}
	}
	if card.MeasuredFreeMiB-g.MarginMiB < pod.MemoryMiB {
		return model.Decision{Admit: false, Reason: ReasonMeasuredShortfall}
	}
	return model.Decision{Admit: true, Reason: ReasonOK}
}
