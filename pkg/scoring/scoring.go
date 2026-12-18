// Package scoring ranks feasible cards.
package scoring

import (
	"math"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

// Weights controls the contribution of each signal. A zero weight removes the
// signal; if every weight is zero the score is zero.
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
	// SensitiveUsedMiB on a non-sensitive pod. model.Card cannot distinguish
	// "the collector reported no sensitive work" from "sensitive attribution
	// was not reported"; the default false preserves the existing one-way
	// policy (zero is treated as no sensitive occupancy). When true and
	// SensitiveUsedMiB is zero, MeasuredUsedMiB is used as the upper bound on
	// possible sensitive occupancy.
	SensitiveUsedUnknown bool
}

// Score returns a 0..100 score for placing the pod on the card. A card that
// cannot hold the request, an invalid card, or a malformed request scores 0,
// so a score never overrides a hard constraint.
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
	// A score must never override a memory hard constraint. Check both views so
	// a declared fit on a card with no measured room (or the reverse) scores 0.
	if pod.MemoryMiB > card.DeclaredFreeMiB || pod.MemoryMiB > card.MeasuredFreeMiB {
		return 0
	}
	if s.Weights.Interference < 0 || s.Weights.Gap < 0 || s.Weights.Packing < 0 {
		return 0
	}

	// The interference term is a policy input. A sensitive workload prefers a
	// card with low measured used memory. A non-sensitive workload avoids a
	// card that already hosts sensitive work, so a later noisy pod cannot undo
	// an earlier isolation decision.
	var interference float64
	if pod.Sensitive {
		// Compute measured used + pod memory without overflowing int64; the
		// result is clamped to the card total below.
		projected := card.MemoryMiB
		if pod.MemoryMiB <= card.MemoryMiB-card.MeasuredUsedMiB {
			projected = card.MeasuredUsedMiB + pod.MemoryMiB
		}
		interference = clamp(100 - float64(projected)*100/float64(card.MemoryMiB))
	} else {
		sensitiveUsed := card.SensitiveUsedMiB
		if s.SensitiveUsedUnknown && sensitiveUsed == 0 {
			sensitiveUsed = card.MeasuredUsedMiB
		}
		interference = clamp(100 - float64(sensitiveUsed)*100/float64(card.MemoryMiB))
	}
	// Both free values are validated to 0..MemoryMiB, so GapMiB cannot
	// overflow int64 here.
	gap := clamp(100 - float64(card.GapMiB())*100/float64(card.MemoryMiB))
	packing := clamp(float64(card.UsedSlices+pod.Slices) * 100 / float64(card.SliceCount))
	total := s.Weights.Interference + s.Weights.Gap + s.Weights.Packing
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return 0
	}
	score := (s.Weights.Interference*interference +
		s.Weights.Gap*gap +
		s.Weights.Packing*packing) / total
	if math.IsNaN(score) || math.IsInf(score, 0) {
		return 0
	}
	return clamp(score)
}

// validScoringCard rejects negative or out-of-range fields and bounds the
// declared/measured free values by total memory so GapMiB and packing
// arithmetic cannot overflow. It intentionally does not require measured
// free + used == total because some callers supply partial snapshots with one
// measured component; the hard-constraint checks above still require both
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
