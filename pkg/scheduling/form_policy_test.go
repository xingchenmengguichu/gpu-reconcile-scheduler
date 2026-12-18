package scheduling

import (
	"errors"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func formPolicyCards() []model.Card {
	return []model.Card{
		{
			ID: "card-a", Node: "node-a", Form: model.FormWhole, SliceCount: 4, UsedSlices: 0,
			MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		},
		{
			ID: "card-b", Node: "node-b", Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 0,
			MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		},
	}
}

func TestSchedulingStrictFormPolicyZeroesRejectedCards(t *testing.T) {
	cards := formPolicyCards()
	partial := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}
	policy := Policy{Base: scoring.Scorer{Weights: testBaseWeights}, FormPolicy: feasibility.FormPolicyStrict}
	scores, err := policy.Score(Request{Pod: partial, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]float64{}
	for _, score := range scores {
		byID[score.CardID] = score.Score
	}
	if byID["card-a"] != 0 {
		t.Fatalf("strict partial whole card score = %f, want 0", byID["card-a"])
	}
	if byID["card-b"] <= 0 {
		t.Fatalf("strict timeslice card score = %f, want > 0", byID["card-b"])
	}

	full := model.Pod{ID: "full", Slices: 4, MemoryMiB: 8192}
	scores, err = policy.Score(Request{Pod: full, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	for _, score := range scores {
		if score.CardID == "card-a" && score.Score <= 0 {
			t.Fatalf("strict full-card score = %f, want > 0", score.Score)
		}
	}
}

func TestSchedulingStrictFormPolicyRejectsEmptyForm(t *testing.T) {
	cards := []model.Card{{
		ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
	}}
	pod := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}
	scores, err := (Policy{
		Base:       scoring.Scorer{Weights: testBaseWeights},
		FormPolicy: feasibility.FormPolicyStrict,
	}).Score(Request{Pod: pod, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) != 1 || scores[0].Score != 0 {
		t.Fatalf("empty form scores = %+v, want 0", scores)
	}
}

func TestSchedulingStrictFormPolicyOverridesOptInWeights(t *testing.T) {
	cards := formPolicyCards()
	partial := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}
	policy := Policy{
		Base:       scoring.Scorer{Weights: testBaseWeights},
		Weights:    Weights{Fragmentation: 100, Topology: 100},
		Topology:   testPolicyTopology(t),
		FormPolicy: feasibility.FormPolicyStrict,
	}
	scores, err := policy.Score(Request{Pod: partial, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	for _, score := range scores {
		if score.CardID == "card-a" && score.Score != 0 {
			t.Fatalf("opt-in weights override strict form policy: card-a score = %f", score.Score)
		}
		if score.CardID == "card-b" && score.Score <= 0 {
			t.Fatalf("timeslice card score = %f, want > 0", score.Score)
		}
	}
}

func TestSchedulingFormPolicyValidationAndBaseParity(t *testing.T) {
	cards := formPolicyCards()
	partial := model.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024}

	zero, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}}).Score(Request{Pod: partial, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, FormPolicy: feasibility.FormPolicyLegacy}).Score(Request{Pod: partial, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	if len(zero) != len(legacy) {
		t.Fatalf("legacy lengths %d/%d", len(zero), len(legacy))
	}
	for i := range zero {
		if zero[i] != legacy[i] {
			t.Fatalf("legacy parity mismatch: %+v vs %+v", zero[i], legacy[i])
		}
	}

	if _, err := (Policy{Base: scoring.Scorer{Weights: testBaseWeights}, FormPolicy: feasibility.FormPolicy("bogus")}).
		Score(Request{Pod: partial, Inventory: cards}); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("invalid form policy err = %v, want ErrInvalidPolicy", err)
	}
	if _, err := (Policy{
		Base:       scoring.Scorer{Weights: testBaseWeights, FormPolicy: feasibility.FormPolicyStrict},
		FormPolicy: feasibility.FormPolicyLegacy,
	}).Score(Request{Pod: partial, Inventory: cards}); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("conflicting form policy err = %v, want ErrInvalidPolicy", err)
	}

	baseOnly, err := (Policy{
		Base: scoring.Scorer{Weights: testBaseWeights, FormPolicy: feasibility.FormPolicyStrict},
	}).Score(Request{Pod: partial, Inventory: cards})
	if err != nil {
		t.Fatal(err)
	}
	for _, score := range baseOnly {
		if score.CardID == "card-a" && score.Score != 0 {
			t.Fatalf("base strict form policy ignored: card-a score = %f", score.Score)
		}
	}
}
