package replay

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

var benchmarkDecision Decision

func BenchmarkDecision(b *testing.B) {
	cards, pods := latencyInputs()
	gate := reconcile.Gate{MarginMiB: 512}
	checker := feasibility.Checker{}
	weights := scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decision := Decide("scored", cards, pods[i%len(pods)], gate, checker, weights)
		if decision.Scanned != len(cards) {
			b.Fatalf("decision scanned %d cards, want %d", decision.Scanned, len(cards))
		}
		benchmarkDecision = decision
	}
}
