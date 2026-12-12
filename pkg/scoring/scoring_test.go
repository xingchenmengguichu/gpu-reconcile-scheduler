package scoring

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestQuietCardScoresHigher(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 2, Accounting: 1, Fragmentation: 0.5}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024, Sensitive: true}
	quiet := model.Card{ID: "quiet", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	noisy := model.Card{ID: "noisy", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 4096}

	if scorer.Score(pod, quiet) <= scorer.Score(pod, noisy) {
		t.Fatalf("quiet card should score higher: quiet=%f noisy=%f",
			scorer.Score(pod, quiet), scorer.Score(pod, noisy))
	}
}

func TestNonSensitiveIgnoresInterference(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	quiet := model.Card{ID: "quiet", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	noisy := model.Card{ID: "noisy", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 4096}
	if scorer.Score(pod, quiet) != scorer.Score(pod, noisy) {
		t.Fatalf("non-sensitive pod should be neutral: quiet=%f noisy=%f",
			scorer.Score(pod, quiet), scorer.Score(pod, noisy))
	}
}

func TestAccountingPenalty(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1, Accounting: 1, Fragmentation: 0}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	aligned := model.Card{ID: "aligned", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	gapped := model.Card{ID: "gapped", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096}

	if scorer.Score(pod, aligned) <= scorer.Score(pod, gapped) {
		t.Fatalf("aligned card should score higher: aligned=%f gapped=%f",
			scorer.Score(pod, aligned), scorer.Score(pod, gapped))
	}
}

func TestScoreBounds(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 2, Accounting: 1, Fragmentation: 0.5}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	cases := []model.Card{
		{ID: "full", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		{ID: "gap", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096},
		{ID: "oversubscribed", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 0, MeasuredUsedMiB: 16384},
		{ID: "negative-gap", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 0, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 0},
	}
	for _, card := range cases {
		score := scorer.Score(pod, card)
		if score < 0 || score > 100 {
			t.Fatalf("%s score = %f, want 0..100", card.ID, score)
		}
	}
}

func TestZeroWeights(t *testing.T) {
	scorer := Scorer{}
	if score := scorer.Score(model.Pod{}, model.Card{MemoryMiB: 8192}); score != 0 {
		t.Fatalf("score = %f, want 0", score)
	}
}

func TestInvalidCardScoresZero(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1, Accounting: 1, Fragmentation: 1}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	if score := scorer.Score(pod, model.Card{ID: "empty", MemoryMiB: 0, SliceCount: 0}); score != 0 {
		t.Fatalf("empty card score = %f, want 0", score)
	}
}
