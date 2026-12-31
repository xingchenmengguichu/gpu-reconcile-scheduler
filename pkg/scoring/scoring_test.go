package scoring

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestQuietCardScoresHigher(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 2, Gap: 1, Packing: 0.5}}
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

func TestGapPenalty(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1, Gap: 1, Packing: 0}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	aligned := model.Card{ID: "aligned", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	gapped := model.Card{ID: "gapped", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096}

	if scorer.Score(pod, aligned) <= scorer.Score(pod, gapped) {
		t.Fatalf("aligned card should score higher: aligned=%f gapped=%f",
			scorer.Score(pod, aligned), scorer.Score(pod, gapped))
	}
}

func TestPackingPrefersFullerCard(t *testing.T) {
	scorer := Scorer{Weights: Weights{Packing: 1}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	small := model.Card{
		ID: "small", SliceCount: 2, UsedSlices: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
	}
	large := model.Card{
		ID: "large", SliceCount: 8,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	if scorer.Score(pod, small) <= scorer.Score(pod, large) {
		t.Fatalf("best-fit should prefer the fuller card: small=%f large=%f",
			scorer.Score(pod, small), scorer.Score(pod, large))
	}
}

func TestNonSensitiveAvoidsSensitiveCard(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	sensitive := model.Card{
		ID: "sensitive", SliceCount: 8, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, SensitiveUsedMiB: 4096,
	}
	quiet := model.Card{
		ID: "quiet", SliceCount: 8, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	if scorer.Score(pod, quiet) <= scorer.Score(pod, sensitive) {
		t.Fatalf("a non-sensitive pod should avoid sensitive occupancy: quiet=%f sensitive=%f",
			scorer.Score(pod, quiet), scorer.Score(pod, sensitive))
	}
}

func TestInfeasibleCardScoresZero(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1, Gap: 1, Packing: 1}}
	pod := model.Pod{Slices: 2, MemoryMiB: 1024}
	card := model.Card{
		ID: "full", SliceCount: 2, UsedSlices: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	if score := scorer.Score(pod, card); score != 0 {
		t.Fatalf("a card without enough free slices should score 0, got %f", score)
	}
}

func TestScoreRejectsInsufficientMemory(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1, Gap: 1, Packing: 1}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	cases := []struct {
		name string
		card model.Card
	}{
		{
			name: "declared-short",
			card: model.Card{
				ID: "declared-short", SliceCount: 8, MemoryMiB: 8192,
				DeclaredFreeMiB: 512, MeasuredFreeMiB: 8192,
			},
		},
		{
			name: "measured-short",
			card: model.Card{
				ID: "measured-short", SliceCount: 8, MemoryMiB: 8192,
				DeclaredFreeMiB: 8192, MeasuredFreeMiB: 512,
			},
		},
	}
	for _, tc := range cases {
		if score := scorer.Score(pod, tc.card); score != 0 {
			t.Fatalf("%s: card without enough memory should score 0, got %f", tc.name, score)
		}
	}
	exact := model.Card{
		ID: "exact", SliceCount: 8, MemoryMiB: 8192,
		DeclaredFreeMiB: 1024, MeasuredFreeMiB: 1024,
	}
	if score := scorer.Score(pod, exact); score <= 0 {
		t.Fatalf("a card with exactly enough memory should score above 0, got %f", score)
	}
}

func TestScoreBounds(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 2, Gap: 1, Packing: 0.5}}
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
	scorer := Scorer{Weights: Weights{Interference: 1, Gap: 1, Packing: 1}}
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	if score := scorer.Score(pod, model.Card{ID: "empty", MemoryMiB: 0, SliceCount: 0}); score != 0 {
		t.Fatalf("empty card score = %f, want 0", score)
	}
	invalid := []struct {
		name string
		card model.Card
	}{
		{"negative used slices", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, UsedSlices: -1}},
		{"used slices above total", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, UsedSlices: 5}},
		{"negative declared free", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: -1, MeasuredFreeMiB: 8192}},
		{"declared free above total", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8193, MeasuredFreeMiB: 8192}},
		{"negative measured free", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: -1}},
		{"measured free above total", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8193}},
		{"negative measured used", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredUsedMiB: -1}},
		{"measured used above total", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 8193}},
		{"negative sensitive used", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, SensitiveUsedMiB: -1}},
		{"sensitive used above total", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, SensitiveUsedMiB: 8193}},
		{"gap subtraction cannot overflow", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: -1}},
		{"max int card with negative measured free", model.Card{ID: "bad", SliceCount: 4, MemoryMiB: 1<<63 - 1, DeclaredFreeMiB: 1<<63 - 1, MeasuredFreeMiB: -1}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if score := scorer.Score(pod, tc.card); score != 0 {
				t.Fatalf("invalid card score = %f, want 0", score)
			}
		})
	}
}

func TestSensitiveUsedUnknownOptInIsConservative(t *testing.T) {
	pod := model.Pod{Slices: 1, MemoryMiB: 1024}
	unknown := model.Card{
		ID: "unknown", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096,
	}
	quiet := model.Card{
		ID: "quiet", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	weights := Weights{Interference: 1}
	defaultScorer := Scorer{Weights: weights}
	optIn := Scorer{Weights: weights, SensitiveUsedUnknown: true}
	if got := defaultScorer.Score(pod, unknown); got != 100 {
		t.Fatalf("default score = %f, want 100 (zero sensitive used treated as none)", got)
	}
	if got := optIn.Score(pod, unknown); got != 50 {
		t.Fatalf("conservative score = %f, want 50 (4096/8192 unknown sensitive)", got)
	}
	if got := optIn.Score(pod, quiet); got != 100 {
		t.Fatalf("quiet conservative score = %f, want 100", got)
	}
	// A reported sensitive value is still used as reported even with the opt-in.
	reported := unknown
	reported.SensitiveUsedMiB = 2048
	if got := optIn.Score(pod, reported); got != 75 {
		t.Fatalf("reported sensitive score = %f, want 75", got)
	}
	// The default behavior is unchanged for the same reported value.
	if got := defaultScorer.Score(pod, reported); got != 75 {
		t.Fatalf("default reported sensitive score = %f, want 75", got)
	}
}

func TestFormPolicyScoring(t *testing.T) {
	weights := Weights{Interference: 1, Gap: 1, Packing: 0.5}
	whole := model.Card{
		ID: "whole", Form: model.FormWhole, SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	timeslice := model.Card{
		ID: "timeslice", Form: model.FormTimeSlice, SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	emptyForm := model.Card{
		ID: "empty", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	fullPod := model.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	partialPod := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}

	legacy := Scorer{Weights: weights}
	if legacy.Score(partialPod, whole) <= 0 {
		t.Fatal("legacy whole-card partial score should stay positive")
	}
	strict := Scorer{Weights: weights, FormPolicy: feasibility.FormPolicyStrict}
	if score := strict.Score(partialPod, whole); score != 0 {
		t.Fatalf("strict partial whole-card score = %f, want 0", score)
	}
	if score := strict.Score(fullPod, whole); score <= 0 {
		t.Fatalf("strict full-card score = %f, want > 0", score)
	}
	if score := strict.Score(partialPod, timeslice); score <= 0 {
		t.Fatalf("strict timeslice partial score = %f, want > 0", score)
	}
	if score := strict.Score(partialPod, emptyForm); score != 0 {
		t.Fatalf("strict empty-form score = %f, want 0", score)
	}
	if score := strict.Score(fullPod, model.Card{
		ID: "unknown", Form: model.Form("mig"), SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}); score != 0 {
		t.Fatalf("strict unknown-form score = %f, want 0", score)
	}
	if score := (Scorer{Weights: weights, FormPolicy: feasibility.FormPolicy("bogus")}).Score(partialPod, timeslice); score != 0 {
		t.Fatalf("invalid policy score = %f, want 0", score)
	}
	// Zero and explicit legacy policies must match exactly.
	for _, pod := range []model.Pod{fullPod, partialPod} {
		for _, card := range []model.Card{whole, timeslice, emptyForm} {
			got := (Scorer{Weights: weights, FormPolicy: feasibility.FormPolicyLegacy}).Score(pod, card)
			want := legacy.Score(pod, card)
			if got != want {
				t.Fatalf("legacy score mismatch for %s/%s: got %f want %f", pod.ID, card.ID, got, want)
			}
		}
	}
}

func TestFormPolicyScoringRejectsOccupiedExclusiveCard(t *testing.T) {
	card := model.Card{
		ID: "occupied-whole", Form: model.FormWhole, SliceCount: 8, UsedSlices: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 7168, MeasuredFreeMiB: 7168,
	}
	pod := model.Pod{ID: "small", Slices: 1, MemoryMiB: 1024}
	weights := Weights{Interference: 1, Gap: 1, Packing: 1}
	legacy := Scorer{Weights: weights}
	if score := legacy.Score(pod, card); score <= 0 {
		t.Fatalf("legacy occupied whole-card score = %f, want > 0", score)
	}
	strict := Scorer{Weights: weights, FormPolicy: feasibility.FormPolicyStrict}
	if score := strict.Score(pod, card); score != 0 {
		t.Fatalf("strict occupied whole-card score = %f, want 0", score)
	}
	card.Form = model.FormVGPU
	if score := strict.Score(pod, card); score != 0 {
		t.Fatalf("strict occupied vgpu-card score = %f, want 0", score)
	}
}

func TestScoreExactSignals(t *testing.T) {
	card := model.Card{
		ID: "card-0", SliceCount: 10, UsedSlices: 2,
		MemoryMiB: 10_000, DeclaredFreeMiB: 7_000, MeasuredFreeMiB: 6_000,
		MeasuredUsedMiB: 4_000, SensitiveUsedMiB: 1_000,
	}
	pod := model.Pod{ID: "pod-0", Slices: 3, MemoryMiB: 2_000}
	cases := []struct {
		name   string
		pod    model.Pod
		weight Weights
		want   float64
	}{
		{
			name: "sensitive interference", pod: withSensitive(pod, true),
			weight: Weights{Interference: 1}, want: 40,
		},
		{
			name: "non-sensitive interference", pod: pod,
			weight: Weights{Interference: 1}, want: 90,
		},
		{
			name: "gap signal", pod: pod,
			weight: Weights{Gap: 1}, want: 90,
		},
		{
			name: "packing signal", pod: pod,
			weight: Weights{Packing: 1}, want: 50,
		},
		{
			name: "weighted average", pod: withSensitive(pod, true),
			weight: Weights{Interference: 1, Gap: 1, Packing: 1}, want: 60,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := (Scorer{Weights: tc.weight}).Score(tc.pod, card)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("score = %f, want %f", got, tc.want)
			}
		})
	}

	negativeGapCard := model.Card{
		ID: "negative-gap", SliceCount: 10, MemoryMiB: 10_000,
		DeclaredFreeMiB: 4_000, MeasuredFreeMiB: 9_000,
	}
	if got := (Scorer{Weights: Weights{Gap: 1}}).Score(pod, negativeGapCard); got != 100 {
		t.Fatalf("clamped negative gap score = %f, want 100", got)
	}
}

func withSensitive(pod model.Pod, sensitive bool) model.Pod {
	pod.Sensitive = sensitive
	return pod
}

func TestScoreDegenerateWeights(t *testing.T) {
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1_024}
	card := model.Card{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	cases := []struct {
		name    string
		weights Weights
		want    float64
	}{
		{"all zero", Weights{}, 0},
		{"only gap", Weights{Gap: 1}, 100},
		{"only packing", Weights{Packing: 1}, 25},
		{"negative interference", Weights{Interference: -1, Gap: 1}, 0},
		{"negative gap", Weights{Interference: 1, Gap: -1}, 0},
		{"negative packing", Weights{Interference: 1, Packing: -1}, 0},
		{"nan interference", Weights{Interference: math.NaN(), Gap: 1}, 0},
		{"nan gap", Weights{Gap: math.NaN(), Packing: 1}, 0},
		{"nan packing", Weights{Interference: 1, Packing: math.NaN()}, 0},
		{"positive infinity interference", Weights{Interference: math.Inf(1), Gap: 1}, 0},
		{"positive infinity gap", Weights{Gap: math.Inf(1)}, 0},
		{"negative infinity packing", Weights{Packing: math.Inf(-1)}, 0},
		{"overflowing weight total", Weights{Interference: math.MaxFloat64, Gap: math.MaxFloat64}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Scorer{Weights: tc.weights}).Score(pod, card); got != tc.want {
				t.Fatalf("score = %f, want %f", got, tc.want)
			}
		})
	}
}

func TestScoreRejectsMalformedAndExtremeInputs(t *testing.T) {
	scorer := Scorer{Weights: Weights{Interference: 1, Gap: 1, Packing: 1}}
	card := model.Card{
		ID: "card-0", SliceCount: 4, MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}
	if score := scorer.Score(model.Pod{Slices: -1, MemoryMiB: 1_024}, card); score != 0 {
		t.Fatalf("negative slices score = %f, want 0", score)
	}
	if score := scorer.Score(model.Pod{Slices: 1, MemoryMiB: -1}, card); score != 0 {
		t.Fatalf("negative memory score = %f, want 0", score)
	}

	max := int64(math.MaxInt64)
	extreme := []struct {
		name string
		pod  model.Pod
		card model.Card
	}{
		{
			name: "maximum card values",
			pod:  model.Pod{Slices: 1, MemoryMiB: 1_024},
			card: model.Card{
				ID: "max-card", SliceCount: int(^uint(0) >> 1), MemoryMiB: max,
				DeclaredFreeMiB: max, MeasuredFreeMiB: max,
			},
		},
		{
			name: "maximum measured used and request memory",
			pod:  model.Pod{Slices: 1, MemoryMiB: 1_024, Sensitive: true},
			card: model.Card{
				ID: "max-used", SliceCount: int(^uint(0) >> 1), MemoryMiB: max,
				DeclaredFreeMiB: max, MeasuredFreeMiB: max, MeasuredUsedMiB: max,
			},
		},
		{
			name: "maximum sensitive attribution",
			pod:  model.Pod{Slices: 1, MemoryMiB: 1_024},
			card: model.Card{
				ID: "max-sensitive", SliceCount: int(^uint(0) >> 1), MemoryMiB: max,
				DeclaredFreeMiB: max, MeasuredFreeMiB: max, SensitiveUsedMiB: max,
			},
		},
	}
	for _, tc := range extreme {
		t.Run(tc.name, func(t *testing.T) {
			score := scorer.Score(tc.pod, tc.card)
			if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 100 {
				t.Fatalf("extreme score = %f, want finite 0..100", score)
			}
		})
	}
}

func TestSensitiveUsedUnknownOnlyAffectsNonSensitivePods(t *testing.T) {
	card := model.Card{
		ID: "card-0", SliceCount: 10, MemoryMiB: 10_000,
		DeclaredFreeMiB: 6_000, MeasuredFreeMiB: 6_000, MeasuredUsedMiB: 4_000,
	}
	weights := Weights{Interference: 1}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1_000}
	defaultScorer := Scorer{Weights: weights}
	optIn := Scorer{Weights: weights, SensitiveUsedUnknown: true}

	if got := defaultScorer.Score(pod, card); got != 100 {
		t.Fatalf("default non-sensitive score = %f, want 100", got)
	}
	if got := optIn.Score(pod, card); got != 60 {
		t.Fatalf("opt-in non-sensitive score = %f, want 60", got)
	}
	sensitivePod := withSensitive(pod, true)
	if got := defaultScorer.Score(sensitivePod, card); got != 50 {
		t.Fatalf("default sensitive score = %f, want 50", got)
	}
	if got := optIn.Score(sensitivePod, card); got != 50 {
		t.Fatalf("opt-in sensitive score = %f, want 50", got)
	}
}
