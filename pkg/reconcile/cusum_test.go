package reconcile

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func seqCard(declared, measured int64) model.Card {
	return model.Card{
		ID: "card-1", Node: "node-a", SliceCount: 8, MemoryMiB: 4096,
		DeclaredFreeMiB: declared, MeasuredFreeMiB: measured, MeasuredAtMillis: 900,
	}
}

var seqPod = model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}

var seqGate = Gate{MarginMiB: 128, MaxAgeMillis: 1000, NowMillis: 1000}

func mustSequential(t *testing.T, cfg SequentialConfig) *Sequential {
	t.Helper()
	seq, err := NewSequential(cfg)
	if err != nil {
		t.Fatalf("NewSequential: %v", err)
	}
	return seq
}

func TestSequentialGatePassesSmallGap(t *testing.T) {
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, SoftMiB: 256, ReferenceMiB: 4, ThresholdMiB: 30, Warmup: 1,
	})
	card := seqCard(2176, 2048) // gap 128 <= soft
	for i := 0; i < 20; i++ {
		seq.Observe(card)
	}
	if decision := seq.Check(seqPod, card); !decision.Admit {
		t.Fatalf("small gap rejected: %+v", decision)
	}
}

func TestSequentialGateAlarmsOnPersistentGap(t *testing.T) {
	cfg := SequentialConfig{
		Gate: seqGate, SoftMiB: 512, ReferenceMiB: 4, ThresholdMiB: 30, Warmup: 2,
	}
	seq := mustSequential(t, cfg)
	card := seqCard(4096, 2048) // gap 2048
	seq.Observe(card)
	if decision := seq.Check(seqPod, card); !decision.Admit {
		t.Fatalf("alarmed before warmup: %+v", decision)
	}
	for i := 0; i < 5; i++ {
		seq.Observe(card)
	}
	if decision := seq.Check(seqPod, card); decision.Admit || decision.Reason != ReasonCUSUM {
		t.Fatalf("persistent gap decision = %+v, want cusum_gap", decision)
	}
}

func TestSequentialGateIgnoresSingleSpike(t *testing.T) {
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, SoftMiB: 16, ReferenceMiB: 4, ThresholdMiB: 30, Warmup: 1,
	})
	// gap 30 gives score 26 once, below the 30 threshold; zero-gap samples decay it.
	card := seqCard(2078, 2048)
	seq.Observe(card)
	for i := 0; i < 5; i++ {
		seq.Observe(seqCard(2048, 2048))
	}
	if decision := seq.Check(seqPod, card); !decision.Admit {
		t.Fatalf("single spike rejected: %+v", decision)
	}
}

func TestSequentialGateHardRejects(t *testing.T) {
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, SoftMiB: 16, HardMiB: 512, ReferenceMiB: 4, ThresholdMiB: 30, Warmup: 1,
	})
	card := seqCard(4096, 1024) // gap 3072 > hard 512; measured 1024-128 < 1024 would also fail fixed
	// Use a request that fits the measured card so the hard gap check is reached.
	pod := model.Pod{ID: "small", Slices: 1, MemoryMiB: 512}
	if decision := seq.Check(pod, card); decision.Admit || decision.Reason != ReasonGapHard {
		t.Fatalf("hard gap decision = %+v, want gap_hard", decision)
	}
}

func TestSequentialGateBaselineAbsorbsStaticOffset(t *testing.T) {
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, Mode: ModeBaseline, ReferenceMiB: 4, ThresholdMiB: 20,
		Warmup: 1, BaselineWarmup: 3,
	})
	static := seqCard(2088, 2048) // gap 40
	for i := 0; i < 3; i++ {
		seq.Observe(static)
	}
	// Baseline is ready at 40; a residual of 0 must not alarm.
	for i := 0; i < 5; i++ {
		seq.Observe(static)
	}
	if decision := seq.Check(seqPod, static); !decision.Admit {
		t.Fatalf("static offset rejected after baseline: %+v", decision)
	}
	// A new gap of 80 leaves a residual of 40 and must alarm.
	for i := 0; i < 3; i++ {
		seq.Observe(seqCard(2128, 2048))
	}
	if decision := seq.Check(seqPod, static); decision.Admit || decision.Reason != ReasonCUSUM {
		t.Fatalf("post-baseline drift decision = %+v, want cusum_gap", decision)
	}
}

func TestSequentialGateStaleSkipsObservation(t *testing.T) {
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, SoftMiB: 512, ReferenceMiB: 4, ThresholdMiB: 30, Warmup: 1,
	})
	stale := seqCard(4096, 2048)
	stale.Stale = true
	seq.Observe(stale)
	if score := seq.Score("card-1"); score != 0 || seq.Samples("card-1") != 0 {
		t.Fatalf("stale sample advanced the statistic: score %v samples %d", score, seq.Samples("card-1"))
	}
	if decision := seq.Check(seqPod, stale); decision.Admit || decision.Reason != ReasonStale {
		t.Fatalf("stale decision = %+v, want stale_telemetry", decision)
	}
}

func TestSequentialGateKeepsFixedShortfall(t *testing.T) {
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, SoftMiB: 512, ReferenceMiB: 4, ThresholdMiB: 30, Warmup: 1,
	})
	card := seqCard(4096, 500) // measured 500 - 128 < 1024
	if decision := seq.Check(seqPod, card); decision.Admit || decision.Reason != ReasonMeasuredShortfall {
		t.Fatalf("shortfall decision = %+v, want measured_shortfall", decision)
	}
}

func TestSequentialGateDisabledAdmits(t *testing.T) {
	gate := seqGate
	gate.Disabled = true
	seq := mustSequential(t, SequentialConfig{Gate: gate, SoftMiB: 16, HardMiB: 16})
	card := seqCard(4096, 1024)
	seq.Observe(card)
	if decision := seq.Check(seqPod, card); !decision.Admit {
		t.Fatalf("disabled sequential gate rejected: %+v", decision)
	}
}

func TestSequentialConfigValidate(t *testing.T) {
	valid := SequentialConfig{
		Gate: seqGate, SoftMiB: 256, HardMiB: 1024, ReferenceMiB: 4, ThresholdMiB: 30,
		Warmup: 1, BaselineWarmup: 0,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if seq, err := NewSequential(valid); err != nil || seq == nil {
		t.Fatalf("NewSequential valid = (%v, %v)", seq, err)
	}
	emptyMode := valid
	emptyMode.Mode = ""
	if _, err := NewSequential(emptyMode); err != nil {
		t.Fatalf("empty mode should default to hysteresis: %v", err)
	}

	invalid := map[string]func(*SequentialConfig){
		"unknown mode":           func(c *SequentialConfig) { c.Mode = "mean" },
		"nan reference":          func(c *SequentialConfig) { c.ReferenceMiB = math.NaN() },
		"inf reference":          func(c *SequentialConfig) { c.ReferenceMiB = math.Inf(1) },
		"negative reference":     func(c *SequentialConfig) { c.ReferenceMiB = -1 },
		"nan threshold":          func(c *SequentialConfig) { c.ThresholdMiB = math.NaN() },
		"inf threshold":          func(c *SequentialConfig) { c.ThresholdMiB = math.Inf(1) },
		"negative threshold":     func(c *SequentialConfig) { c.ThresholdMiB = -1 },
		"negative soft":          func(c *SequentialConfig) { c.SoftMiB = -1 },
		"negative hard":          func(c *SequentialConfig) { c.HardMiB = -1 },
		"negative warmup":        func(c *SequentialConfig) { c.Warmup = -1 },
		"negative baseline warm": func(c *SequentialConfig) { c.BaselineWarmup = -1 },
		"negative gate margin":   func(c *SequentialConfig) { c.Gate.MarginMiB = -1 },
		"negative gate age":      func(c *SequentialConfig) { c.Gate.MaxAgeMillis = -1 },
		"negative declared age":  func(c *SequentialConfig) { c.Gate.DeclaredMaxAgeMillis = -1 },
		"negative gate clock":    func(c *SequentialConfig) { c.Gate.NowMillis = -1 },
	}
	for name, mutate := range invalid {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("Validate accepted invalid config")
			}
			if seq, err := NewSequential(cfg); err == nil || seq != nil {
				t.Fatalf("NewSequential invalid = (%v, %v), want error", seq, err)
			}
		})
	}
}

func TestSequentialGateSubSoftGapsDoNotAccumulate(t *testing.T) {
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, SoftMiB: 256, ReferenceMiB: 4, ThresholdMiB: 300, Warmup: 1,
	})
	small := seqCard(2176, 2048) // gap 128 <= soft
	for i := 0; i < 30; i++ {
		seq.Observe(small)
	}
	if score := seq.Score("card-1"); score != 0 {
		t.Fatalf("sub-soft observations accumulated score %v, want 0", score)
	}
	rise := seqCard(2308, 2048) // gap 260, just above soft 256
	if decision := seq.Check(seqPod, rise); !decision.Admit {
		t.Fatalf("single small rise rejected from latent score: %+v", decision)
	}
	seq.Observe(rise)
	if decision := seq.Check(seqPod, rise); !decision.Admit {
		t.Fatalf("one small rise should stay below threshold: %+v", decision)
	}
	seq.Observe(rise)
	if decision := seq.Check(seqPod, rise); decision.Admit || decision.Reason != ReasonCUSUM {
		t.Fatalf("persistent rise decision = %+v, want cusum_gap", decision)
	}
}

func TestSequentialGateGapExtremesDoNotOverflow(t *testing.T) {
	extreme := model.Card{
		ID: "card-extreme", Node: "node-a", SliceCount: 8, MemoryMiB: 1 << 20,
		DeclaredFreeMiB: math.MaxInt64, MeasuredFreeMiB: -1,
	}
	if gap := gapMiB(extreme); gap <= 0 || math.IsNaN(gap) || math.IsInf(gap, 0) {
		t.Fatalf("gapMiB extreme = %v, want positive finite diff", gap)
	}
	seq := mustSequential(t, SequentialConfig{
		Gate: seqGate, SoftMiB: 16, ReferenceMiB: 4, ThresholdMiB: 30, Warmup: 1,
	})
	seq.Observe(extreme)
	score := seq.Score("card-extreme")
	if math.IsNaN(score) || math.IsInf(score, 0) || score != 2*30 {
		t.Fatalf("extreme score = %v, want capped %v", score, 2*30)
	}
	if seq.Samples("card-extreme") != 1 {
		t.Fatalf("extreme samples = %d, want 1", seq.Samples("card-extreme"))
	}
}
