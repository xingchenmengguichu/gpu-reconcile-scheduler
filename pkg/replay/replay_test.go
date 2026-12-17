package replay

import (
	"fmt"
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestRunDeterministic(t *testing.T) {
	first := Run()
	second := Run()

	if first.Declared != second.Declared || first.Gate != second.Gate || first.Scored != second.Scored {
		t.Fatalf("trace results are not deterministic:\nfirst=%+v\nsecond=%+v", first, second)
	}
	if !sameFairness(first.Fairness, second.Fairness) {
		t.Fatalf("fairness results are not deterministic: %+v vs %+v", first.Fairness, second.Fairness)
	}
	if first.Declared.StartupFailures == 0 {
		t.Fatal("the declared-only path should hit at least one startup failure during the hidden hold")
	}
	if first.Gate.StartupFailures != 0 {
		t.Fatalf("the gate should not bind a startup failure, got %d", first.Gate.StartupFailures)
	}
	if first.Gate.Started == 0 || first.Scored.Started == 0 {
		t.Fatalf("expected placements, got gate=%d scored=%d", first.Gate.Started, first.Scored.Started)
	}
}

// TestRunExactValues pins the published trace numbers. evidence/README.md
// claims the trace lines are pinned by tests; these assertions are that pin.
func TestRunExactValues(t *testing.T) {
	results := Run()

	if results.Declared.StartupFailures != 1150 {
		t.Fatalf("declared startup failures = %d, want 1150", results.Declared.StartupFailures)
	}
	for name, path := range map[string]PathResult{
		"gate":   results.Gate,
		"scored": results.Scored,
	} {
		if path.Started != 1000 || path.StartupFailures != 0 {
			t.Fatalf("%s = %+v, want started 1000 and 0 startup failures", name, path)
		}
	}
	if results.Declared.Started != 1000 {
		t.Fatalf("declared started = %d, want 1000", results.Declared.Started)
	}
	if !math.IsNaN(results.Fairness.StalePP) {
		t.Fatalf("stale fairness = %v, want NaN for an empty final window", results.Fairness.StalePP)
	}
	if got := fmt.Sprintf("%.2f", results.Fairness.CumulativePP); got != "3.20" {
		t.Fatalf("cumulative fairness = %s pp, want 3.20", got)
	}
}

func sameFairness(a, b FairnessResult) bool {
	return sameFloat(a.StalePP, b.StalePP) && sameFloat(a.CumulativePP, b.CumulativePP)
}

func sameFloat(a, b float64) bool {
	return (math.IsNaN(a) && math.IsNaN(b)) || a == b
}

func TestConfigValidateRejectsInvalidInputs(t *testing.T) {
	if err := DefaultConfig().Validate(); err != nil {
		t.Fatalf("default config rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"negative pods", func(c *Config) { c.Pods = -1 }},
		{"negative cards", func(c *Config) { c.Cards = -1 }},
		{"zero memory", func(c *Config) { c.CardMemoryMiB = 0 }},
		{"zero slices", func(c *Config) { c.CardSliceCount = 0 }},
		{"negative hold", func(c *Config) { c.HiddenHoldMiB = -1 }},
		{"hold exceeds memory", func(c *Config) { c.HiddenHoldMiB = c.CardMemoryMiB + 1 }},
		{"stale window too large", func(c *Config) { c.StaleWindowTicks = c.Ticks + 1 }},
		{"negative stale window", func(c *Config) { c.StaleWindowTicks = -1 }},
		{"zero pod size", func(c *Config) { c.PodSizesMiB = []int64{0} }},
		{"oversized pod", func(c *Config) { c.PodSizesMiB = []int64{c.CardMemoryMiB + 1} }},
		{"empty tenant", func(c *Config) { c.TenantPlan = []string{""} }},
		{"negative margin", func(c *Config) { c.GateMarginMiB = -1 }},
		{"negative deadline", func(c *Config) { c.DeadlineTicks = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestRunConfigNormalizesInvalidInputsWithoutPanic(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Pods = -5
	cfg.Cards = -2
	cfg.HiddenHoldMiB = cfg.CardMemoryMiB + 1024
	cfg.StaleWindowTicks = cfg.Ticks + 100
	results := RunConfig(cfg)
	if results.Gate.Started != 0 || results.Declared.Started != 0 || results.Scored.Started != 0 {
		t.Fatalf("negative counts produced placements: %+v", results)
	}
	if !math.IsNaN(results.Fairness.StalePP) || !math.IsNaN(results.Fairness.CumulativePP) {
		t.Fatalf("empty run fairness = %+v, want NaN", results.Fairness)
	}
}

func TestReleaseHoldClampsToCardMemory(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cards = 2
	cfg.HiddenHoldMiB = cfg.CardMemoryMiB + 8192
	cards := initialCards(cfg.normalized())
	dir := directory.New(cards)
	releaseHold(dir, 1, clampHold(cfg.HiddenHoldMiB, cfg.CardMemoryMiB))
	for _, card := range dir.Snapshot().Cards {
		if !model.ValidMemorySplit(card.MemoryMiB, card.MeasuredFreeMiB, card.MeasuredUsedMiB) {
			t.Fatalf("releaseHold produced invalid split: %+v", card)
		}
		if card.MeasuredFreeMiB != card.MemoryMiB || card.MeasuredUsedMiB != 0 {
			t.Fatalf("hold was not clamped: %+v", card)
		}
	}
}

func TestFairnessUsesActiveOccupancyNotBindTicks(t *testing.T) {
	cfg := Config{
		Pods: 2, Cards: 1, CardsPerNode: 1, Ticks: 2, ArrivalTicks: 1,
		HiddenHoldMiB: 0, HiddenTicks: 99, StaleWindowTicks: 1,
		CardMemoryMiB: 4096, CardSliceCount: 2, PodSizesMiB: []int64{1024, 512},
		TenantPlan: []string{"a", "b"}, SensitiveEvery: 99, GateMarginMiB: 0,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	_, fairness := RunPath("gate", cfg, cfg.Weights)
	// Both pods bind at tick 0 and remain active at tick 1, when the stale
	// window is measured: a=1024, b=512 against a 50/50 target is 16.67pp.
	// Bind-tick accounting would see no bind inside the window and return NaN.
	if math.IsNaN(fairness.StalePP) || math.Abs(fairness.StalePP-16.666666666666664) > 1e-6 {
		t.Fatalf("stale fairness = %v, want 16.67pp occupancy deviation", fairness.StalePP)
	}
	if !sameFloat(fairness.StalePP, fairness.CumulativePP) {
		t.Fatalf("stale/cumulative occupancy fairness = %+v, want equal", fairness)
	}
}

func TestFairnessTreatsEmptyWindowAsUndefined(t *testing.T) {
	cfg := Config{Ticks: 10, StaleWindowTicks: 5, TenantPlan: []string{"a", "b"}}
	byTick := map[int]map[string]float64{
		0: {"a": 100},
		5: {"a": 50, "b": 50},
		9: {"a": 30, "b": 70},
	}
	got := fairness(byTick, cfg)
	if got.StalePP != 10 || got.CumulativePP != 10 {
		t.Fatalf("fairness = %+v, want 10/10", got)
	}
	cfg.StaleWindowTicks = 0
	got = fairness(byTick, cfg)
	if !math.IsNaN(got.StalePP) {
		t.Fatalf("zero-width window stale fairness = %v, want NaN", got.StalePP)
	}
}
