// Package scoring ranks feasible cards.
package scoring

import "github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"

// Weights controls the contribution of each signal. A zero weight removes the
// signal; if every weight is zero the score is zero.
type Weights struct {
	Interference  float64
	Accounting    float64
	Fragmentation float64
}

// Scorer implements the Scorer interface. Higher is better, and the result is
// normalized to 0..100 regardless of the weight scale.
type Scorer struct {
	Weights Weights
}

// Score returns a 0..100 score for placing the pod on the card.
func (s Scorer) Score(pod model.Pod, card model.Card) float64 {
	interference := 100.0
	if card.MemoryMiB > 0 {
		interference = clamp(100 - float64(card.MeasuredUsedMiB)*100/float64(card.MemoryMiB))
	}
	accounting := 100.0
	if card.MemoryMiB > 0 {
		accounting = clamp(100 - float64(card.GapMiB())*100/float64(card.MemoryMiB))
	}
	fragmentation := 100.0
	if card.SliceCount > 0 {
		fragmentation = clamp(float64(card.FreeSlices()-pod.Slices) * 100 / float64(card.SliceCount))
	}
	total := s.Weights.Interference + s.Weights.Accounting + s.Weights.Fragmentation
	if total <= 0 {
		return 0
	}
	return (s.Weights.Interference*interference +
		s.Weights.Accounting*accounting +
		s.Weights.Fragmentation*fragmentation) / total
}

func clamp(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
