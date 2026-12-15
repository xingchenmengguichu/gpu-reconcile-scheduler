package replay

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestCompletionMetrics(t *testing.T) {
	cfg := Config{
		Pods: 30, Cards: 8, CardsPerNode: 8, Ticks: 30, ArrivalTicks: 5,
		HiddenHoldMiB: 0, HiddenTicks: 0, StaleWindowTicks: 5,
		CardMemoryMiB: 4096, CardSliceCount: 8, PodSizesMiB: []int64{1024},
		TenantPlan: []string{"a", "b"}, SensitiveEvery: 99,
		GateMarginMiB: 0, Weights: scoring.Weights{Interference: 1},
		Seed: 7, DeadlineTicks: 2,
	}
	result, _ := RunPath("gate", cfg, cfg.Weights)
	if result.Started == 0 {
		t.Fatal("no pod started")
	}
	if result.Completed < 0 || result.Completed > result.Started {
		t.Fatalf("completed = %d, started = %d", result.Completed, result.Started)
	}
	if result.DeadlineMisses < 0 || result.DeadlineMisses > cfg.Pods {
		t.Fatalf("deadline misses = %d", result.DeadlineMisses)
	}
	if result.Completed > 0 && (result.JCTMedianTicks <= 0 || result.JCTP95Ticks < result.JCTMedianTicks) {
		t.Fatalf("JCT = %.3f/%.3f", result.JCTMedianTicks, result.JCTP95Ticks)
	}
	again, _ := RunPath("gate", cfg, cfg.Weights)
	if result != again {
		t.Fatalf("seeded run is not deterministic: %+v vs %+v", result, again)
	}
}
