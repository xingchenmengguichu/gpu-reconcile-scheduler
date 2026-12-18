package scoring

import (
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
