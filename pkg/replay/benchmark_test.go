package replay

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func BenchmarkDecision(b *testing.B) {
	cards, pods := latencyInputs()
	gate := reconcile.Gate{MarginMiB: 512}
	checker := feasibility.Checker{}
	scorer := scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pod := pods[i%len(pods)]
		card := cards[(i*37)%len(cards)]
		if gate.Check(pod, card).Admit {
			_ = checker.Check(pod, card)
			_ = scorer.Score(pod, card)
		}
	}
}
