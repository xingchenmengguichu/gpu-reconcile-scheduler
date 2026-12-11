// Package scoring ranks feasible cards.
package scoring

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Weights controls the contribution of each signal.
type Weights struct {
	Interference  float64
	Accounting    float64
	Fragmentation float64
}

// Scorer implements the Scorer interface. Higher is better.
type Scorer struct {
	Weights Weights
}

// Score returns a 0..100 score for placing the pod on the card.
func (s Scorer) Score(pod model.Pod, card model.Card) float64 {
	interference := 100.0
	if card.MemoryMiB > 0 {
		interference = 100 - float64(card.MeasuredUsedMiB)*100/float64(card.MemoryMiB)
	}
	accounting := 100.0
	if card.MemoryMiB > 0 {
		accounting = 100 - float64(card.GapMiB())*100/float64(card.MemoryMiB)
	}
	fragmentation := 100.0
	if card.SliceCount > 0 {
		fragmentation = float64(card.FreeSlices()-pod.Slices) * 100 / float64(card.SliceCount)
	}
	return s.Weights.Interference*interference +
		s.Weights.Accounting*accounting +
		s.Weights.Fragmentation*fragmentation
}
