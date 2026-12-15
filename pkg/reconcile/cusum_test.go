package reconcile

import (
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

func TestSequentialGatePassesSmallGap(t *testing.T) {
	seq := NewSequential(SequentialConfig{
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
	seq := NewSequential(cfg)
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
	seq := NewSequential(SequentialConfig{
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
	seq := NewSequential(SequentialConfig{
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
	seq := NewSequential(SequentialConfig{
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
	seq := NewSequential(SequentialConfig{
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
	seq := NewSequential(SequentialConfig{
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
	seq := NewSequential(SequentialConfig{Gate: gate, SoftMiB: 16, HardMiB: 16})
	card := seqCard(4096, 1024)
	seq.Observe(card)
	if decision := seq.Check(seqPod, card); !decision.Admit {
		t.Fatalf("disabled sequential gate rejected: %+v", decision)
	}
}
