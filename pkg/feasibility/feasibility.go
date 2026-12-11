// Package feasibility checks hard placement constraints.
package feasibility

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Checker implements the Feasibility interface.
type Checker struct{}

// Fits reports whether a pod satisfies the card's hard constraints.
func (Checker) Fits(pod model.Pod, card model.Card) bool {
	if card.Stale {
		return false
	}
	if card.FreeSlices() < pod.Slices {
		return false
	}
	return card.DeclaredFreeMiB >= pod.MemoryMiB
}
