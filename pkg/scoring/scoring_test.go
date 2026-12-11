package scoring

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestQuietCardScoresHigher(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 2, Accounting: 1, Fragmentation: 0.5}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	quiet := model.Card{ID: "quiet", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	noisy := model.Card{ID: "noisy", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 4096}

	if scorer.Score(pod, quiet) <= scorer.Score(pod, noisy) {
		t.Fatalf("quiet card should score higher: quiet=%f noisy=%f",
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
