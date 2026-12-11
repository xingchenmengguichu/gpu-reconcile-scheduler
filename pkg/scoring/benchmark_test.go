package scoring

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func BenchmarkScore(b *testing.B) {
	scorer := Scorer{Weights: Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	card := model.Card{ID: "card-0", SliceCount: 8, MemoryMiB: 24576, DeclaredFreeMiB: 16384, MeasuredFreeMiB: 12288, MeasuredUsedMiB: 12288}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		scorer.Score(pod, card)
	}
}
