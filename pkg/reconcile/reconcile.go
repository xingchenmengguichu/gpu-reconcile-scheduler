// Package reconcile implements the pre-bind reconciliation gate.
package reconcile

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Gate compares declared and measured free memory before a bind.
type Gate struct {
	MarginMiB int64
}

// Check returns whether the measured view can satisfy the request.
func (g Gate) Check(pod model.Pod, card model.Card) model.Decision {
	if card.Stale {
		return model.Decision{Admit: false, Reason: "stale telemetry"}
	}
	if card.MeasuredFreeMiB-g.MarginMiB < pod.MemoryMiB {
		return model.Decision{Admit: false, Reason: "measured free below request plus margin"}
	}
	return model.Decision{Admit: true, Reason: "ok"}
}
