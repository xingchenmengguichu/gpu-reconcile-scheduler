package replay

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestDecideScansAllCardsAndMatchesPolicy(t *testing.T) {
	cards := []model.Card{
		{
			ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 4096,
			DeclaredFreeMiB: 4096, MeasuredFreeMiB: 100, MeasuredUsedMiB: 3996,
		},
		{
			ID: "card-b", Node: "node-b", SliceCount: 2, MemoryMiB: 4096,
			DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		},
		{
			ID: "card-c", Node: "node-c", SliceCount: 2, MemoryMiB: 4096,
			DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096,
		},
	}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024}
	gate := reconcile.Gate{MarginMiB: 128}
	checker := feasibility.Checker{}
	weights := scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}

	declared := Decide("declared", cards, pod, gate, checker, weights)
	if !declared.Admitted || declared.Card.ID != "card-b" || !declared.DeclaredFit || declared.Scanned != len(cards) {
		t.Fatalf("declared decision = %+v", declared)
	}
	gateDecision := Decide("gate", cards, pod, gate, checker, weights)
	if !gateDecision.Admitted || gateDecision.Card.ID != "card-b" || gateDecision.Scanned != len(cards) {
		t.Fatalf("gate decision = %+v", gateDecision)
	}
	scored := Decide("scored", cards, pod, gate, checker, weights)
	if !scored.Admitted || scored.Scanned != len(cards) {
		t.Fatalf("scored decision = %+v", scored)
	}
	if scored.Card.ID != "card-b" && scored.Card.ID != "card-c" {
		t.Fatalf("scored chose unexpected card: %+v", scored)
	}

	short := model.Pod{ID: "pod-short", Slices: 1, MemoryMiB: 2048}
	noFitCards := []model.Card{
		{ID: "card-x", Node: "node-x", SliceCount: 2, MemoryMiB: 4096, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 100, MeasuredUsedMiB: 3996},
	}
	noFit := Decide("declared", noFitCards, short, gate, checker, weights)
	if noFit.Admitted || !noFit.DeclaredFit || noFit.Scanned != len(noFitCards) {
		t.Fatalf("declared shortfall decision = %+v", noFit)
	}
}
