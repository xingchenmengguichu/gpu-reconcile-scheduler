// Package scoring ranks feasible cards.
package scoring

import (
	"math"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Weights controls the contribution of each signal. A zero weight removes the
// signal; if every weight is zero or the weight sum is not finite and positive,
// the score is zero.
type Weights struct {
	Interference float64
	// Gap penalizes a card whose declared free memory overstates the measured
	// value.
	Gap float64
	// Packing rewards the best-fit card: the one that is fullest after the
	// placement while still fitting. A high value keeps small pods off empty
	// large cards so a large pod can still use them.
	Packing float64
}

// Scorer implements the Scorer interface. Higher is better, and the result is
// normalized to 0..100 regardless of the weight scale.
type Scorer struct {
	Weights Weights
	// FormPolicy optionally enforces model.Card.Form. Zero and legacy keep
	// the existing aggregate behavior; strict makes whole/vgpu cards exclusive
	// full-card leases and rejects empty/unknown forms with a zero score.
	FormPolicy feasibility.FormPolicy
	// SensitiveUsedUnknown opts into a conservative interpretation of a zero
	// SensitiveUsedMiB on a non-sensitive pod. The default treats zero as no
	// sensitive occupancy; when true, zero falls back to MeasuredUsedMiB as the
	// upper bound on possible sensitive occupancy.
	SensitiveUsedUnknown bool
}

// Score returns a 0..100 score for placing the pod on the card. A card that
// cannot hold the request, an invalid card, or a malformed request scores 0,
// so a score never overrides a hard constraint. Negative and non-finite
// weights also score 0 rather than producing an out-of-range value.
func (s Scorer) Score(pod model.Pod, card model.Card) float64 {
	if card.MemoryMiB <= 0 || card.SliceCount <= 0 || pod.Slices < 0 || pod.MemoryMiB < 0 {
		return 0
	}
	if !validScoringCard(card) {
		return 0
	}
	if decision := feasibility.CheckFormPolicy(s.FormPolicy, pod, card); !decision.Admit {
		return 0
	}
	if pod.Slices > card.FreeSlices() {
		return 0
	}
	// Both free views are hard constraints: a declared fit cannot admit a card
	// with no measured room, and the reverse. The score never hides a shortfall.
	if pod.MemoryMiB > card.DeclaredFreeMiB || pod.MemoryMiB > card.MeasuredFreeMiB {
		return 0
	}
	if s.Weights.Interference < 0 || s.Weights.Gap < 0 || s.Weights.Packing < 0 {
		return 0
	}

	interference := s.interferenceScore(pod, card)
	gap := gapScore(card)
	packing := packingScore(pod, card)
	return weightedAverage(s.Weights, interference, gap, packing)
}

// interferenceScore rewards low measured used memory for a sensitive pod and
// low measured sensitive occupancy for other pods. The projected sensitive
// memory is clamped to the card total before the signal is clamped to 0..100.
func (s Scorer) interferenceScore(pod model.Pod, card model.Card) float64 {
	if pod.Sensitive {
		projected := card.MemoryMiB
		if pod.MemoryMiB <= card.MemoryMiB-card.MeasuredUsedMiB {
			projected = card.MeasuredUsedMiB + pod.MemoryMiB
		}
		return clamp(100 - float64(projected)*100/float64(card.MemoryMiB))
	}
	sensitiveUsed := card.SensitiveUsedMiB
	if s.SensitiveUsedUnknown && sensitiveUsed == 0 {
		sensitiveUsed = card.MeasuredUsedMiB
	}
	return clamp(100 - float64(sensitiveUsed)*100/float64(card.MemoryMiB))
}

// gapScore returns a higher signal when declared free memory is closer to
// measured free memory. Valid cards keep both free values in 0..MemoryMiB, so
// the subtraction cannot overflow int64.
func gapScore(card model.Card) float64 {
	return clamp(100 - float64(card.GapMiB())*100/float64(card.MemoryMiB))
}

// packingScore returns a higher signal for a fuller card after placement.
// The request already fits the free slices, so the sum stays within SliceCount.
func packingScore(pod model.Pod, card model.Card) float64 {
	return clamp(float64(card.UsedSlices+pod.Slices) * 100 / float64(card.SliceCount))
}

// weightedAverage normalizes the three 0..100 signals. A degenerate total or a
// non-finite intermediate result returns 0; the final value is clamped.
func weightedAverage(weights Weights, interference, gap, packing float64) float64 {
	total := weights.Interference + weights.Gap + weights.Packing
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return 0
	}
	score := (weights.Interference*interference +
		weights.Gap*gap +
		weights.Packing*packing) / total
	if math.IsNaN(score) || math.IsInf(score, 0) {
		return 0
	}
	return clamp(score)
}

// validScoringCard rejects negative or out-of-range fields and bounds the
// declared/measured free values by total memory so GapMiB and packing
// arithmetic cannot overflow. It intentionally does not require measured
// free + used == total because some callers supply partial snapshots with one
// measured component; the hard-constraint checks in Score still require both
// free views to fit the request.
func validScoringCard(card model.Card) bool {
	if card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
		return false
	}
	if card.DeclaredFreeMiB < 0 || card.DeclaredFreeMiB > card.MemoryMiB {
		return false
	}
	if card.MeasuredFreeMiB < 0 || card.MeasuredFreeMiB > card.MemoryMiB {
		return false
	}
	if card.MeasuredUsedMiB < 0 || card.MeasuredUsedMiB > card.MemoryMiB {
		return false
	}
	if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.MemoryMiB {
		return false
	}
	return true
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
