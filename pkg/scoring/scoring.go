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

// Score returns a 0..100 score for placing the pod on the card. An invalid card
// or request scores 0, so an unknown or malformed card cannot outrank a healthy
// one.
func (s Scorer) Score(pod model.Pod, card model.Card) float64 {
	if card.MemoryMiB <= 0 || card.SliceCount <= 0 || pod.Slices < 0 || pod.MemoryMiB < 0 {
		return 0
	}
	// The interference term is a policy input: a sensitive workload prefers a
	// card with low measured used memory, while a non-sensitive workload is
	// neutral on this signal. Accounting and fragmentation still apply to both.
	interference := 100.0
	if pod.Sensitive {
		projected := card.MeasuredUsedMiB + pod.MemoryMiB
		if projected > card.MemoryMiB {
			projected = card.MemoryMiB
		}
		interference = clamp(100 - float64(projected)*100/float64(card.MemoryMiB))
	}
	accounting := clamp(100 - float64(card.GapMiB())*100/float64(card.MemoryMiB))
	fragmentation := clamp(float64(card.FreeSlices()-pod.Slices) * 100 / float64(card.SliceCount))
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
