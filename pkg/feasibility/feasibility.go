// Package feasibility checks hard placement constraints.
package feasibility

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Reason codes returned by Check. They are stable strings for metrics and
// audit records.
const (
	ReasonOK             = "ok"
	ReasonStale          = "stale_telemetry"
	ReasonInvalidRequest = "invalid_request"
	ReasonSlices         = "slices"
	ReasonDeclaredMemory = "declared_memory"
)

// Checker implements the Feasibility interface.
type Checker struct{}

// Check reports whether a pod satisfies the card's hard constraints and names
// the first failing constraint.
func (Checker) Check(pod model.Pod, card model.Card) model.Decision {
	if pod.Slices < 0 || pod.MemoryMiB < 0 {
		return model.Decision{Admit: false, Reason: ReasonInvalidRequest}
	}
	if card.Stale {
		return model.Decision{Admit: false, Reason: ReasonStale}
	}
	if card.FreeSlices() < pod.Slices {
		return model.Decision{Admit: false, Reason: ReasonSlices}
	}
	if card.DeclaredFreeMiB < pod.MemoryMiB {
		return model.Decision{Admit: false, Reason: ReasonDeclaredMemory}
	}
	return model.Decision{Admit: true, Reason: ReasonOK}
}

// Fits reports whether a pod satisfies the card's hard constraints.
func (c Checker) Fits(pod model.Pod, card model.Card) bool {
	return c.Check(pod, card).Admit
}
