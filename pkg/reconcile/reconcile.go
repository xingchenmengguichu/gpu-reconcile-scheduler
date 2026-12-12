// Package reconcile implements the pre-bind reconciliation gate.
package reconcile

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Reason codes returned by Check. They are stable strings for metrics and
// audit records.
const (
	ReasonOK                = "ok"
	ReasonStale             = "stale_telemetry"
	ReasonMeasuredShortfall = "measured_shortfall"
	ReasonInvalidRequest    = "invalid_request"
)

// Gate compares declared and measured free memory before a bind.
//
// MaxAgeMillis enables the age check; zero disables it. NowMillis is the
// scheduling cycle's clock; a sample later than NowMillis is rejected as stale
// (clock skew or a forged timestamp). A card with no sample timestamp is stale
// when the age check is enabled. Disabled turns the gate into admit-all; it
// exists for an explicit operator override, not for the default path.
type Gate struct {
	MarginMiB    int64
	MaxAgeMillis int64
	NowMillis    int64
	Disabled     bool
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
	if card.MeasuredFreeMiB-g.MarginMiB < pod.MemoryMiB {
		return model.Decision{Admit: false, Reason: ReasonMeasuredShortfall}
	}
	return model.Decision{Admit: true, Reason: ReasonOK}
}
