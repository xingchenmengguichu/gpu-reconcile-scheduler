// Package reconcile implements the pre-bind reconciliation gate.
package reconcile

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Reason codes returned by Check. They are stable strings for metrics and
// audit records.
const (
	ReasonOK                = "ok"
	ReasonStale             = "stale_telemetry"
	ReasonMeasuredShortfall = "measured_shortfall"
)

// Gate compares declared and measured free memory before a bind.
type Gate struct {
	MarginMiB int64
}

// Check returns whether the measured view can satisfy the request.
func (g Gate) Check(pod model.Pod, card model.Card) model.Decision {
	if card.Stale {
		return model.Decision{Admit: false, Reason: ReasonStale}
	}
	if card.MeasuredFreeMiB-g.MarginMiB < pod.MemoryMiB {
		return model.Decision{Admit: false, Reason: ReasonMeasuredShortfall}
	}
	return model.Decision{Admit: true, Reason: ReasonOK}
}
