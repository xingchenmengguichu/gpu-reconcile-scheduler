package reconcile_test

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	conformanceNowMillis     int64 = 3000
	conformanceMaxAgeMillis  int64 = 1000
	conformanceMarginMiB     int64 = 128
	conformanceRequestMemory int64 = 1536
	conformanceCardMemory    int64 = 2048
	conformanceCardSlices          = 2
	conformanceRequestSlices       = 1
	conformanceMeasuredSafe  int64 = 1664
)

func conformanceGate() reconcile.Gate {
	return reconcile.Gate{
		MarginMiB:    conformanceMarginMiB,
		MaxAgeMillis: conformanceMaxAgeMillis,
		NowMillis:    conformanceNowMillis,
	}
}

func conformanceCard() model.Card {
	return model.Card{
		ID:                 "card-a",
		Node:               "node-a",
		Form:               model.FormTimeSlice,
		SliceCount:         conformanceCardSlices,
		MemoryMiB:          conformanceCardMemory,
		DeclaredFreeMiB:    conformanceCardMemory,
		MeasuredFreeMiB:    conformanceMeasuredSafe,
		MeasuredUsedMiB:    conformanceCardMemory - conformanceMeasuredSafe,
		MeasuredAtMillis:   conformanceNowMillis,
		MeasuredSliceKnown: true,
	}
}

func conformancePod() model.Pod {
	return model.Pod{
		ID:        "pod-conformance",
		PodUID:    "pod-uid-conformance",
		Slices:    conformanceRequestSlices,
		MemoryMiB: conformanceRequestMemory,
	}
}

func TestActiveConformanceGateModelArms(t *testing.T) {
	gate := conformanceGate()
	checker := feasibility.Checker{}
	pod := conformancePod()

	type testCase struct {
		name               string
		mutate             func(*model.Card)
		wantGateAdmit      bool
		wantGateReason     string
		wantFeasible       bool
		wantFeasibleReason string
		wantContractAdmit  bool
	}

	safe := func(card *model.Card) {}
	cases := []testCase{
		{
			name:               "safe snapshot admits",
			mutate:             safe,
			wantGateAdmit:      true,
			wantGateReason:     reconcile.ReasonOK,
			wantFeasible:       true,
			wantFeasibleReason: feasibility.ReasonOK,
			wantContractAdmit:  true,
		},
		{
			name: "abundant snapshot admits",
			mutate: func(card *model.Card) {
				card.MeasuredFreeMiB = conformanceCardMemory
				card.MeasuredUsedMiB = 0
			},
			wantGateAdmit:      true,
			wantGateReason:     reconcile.ReasonOK,
			wantFeasible:       true,
			wantFeasibleReason: feasibility.ReasonOK,
			wantContractAdmit:  true,
		},
		{
			name: "stale flag rejects",
			mutate: func(card *model.Card) {
				card.Stale = true
			},
			wantGateAdmit:      false,
			wantGateReason:     reconcile.ReasonStale,
			wantFeasible:       false,
			wantFeasibleReason: feasibility.ReasonStale,
			wantContractAdmit:  false,
		},
		{
			name: "missing measured sample rejects",
			mutate: func(card *model.Card) {
				card.MeasuredAtMillis = 0
			},
			wantGateAdmit:      false,
			wantGateReason:     reconcile.ReasonStale,
			wantFeasible:       true,
			wantFeasibleReason: feasibility.ReasonOK,
			wantContractAdmit:  false,
		},
		{
			name: "future measured sample rejects",
			mutate: func(card *model.Card) {
				card.MeasuredAtMillis = conformanceNowMillis + 1
			},
			wantGateAdmit:      false,
			wantGateReason:     reconcile.ReasonStale,
			wantFeasible:       true,
			wantFeasibleReason: feasibility.ReasonOK,
			wantContractAdmit:  false,
		},
		{
			name: "old measured sample rejects",
			mutate: func(card *model.Card) {
				card.MeasuredAtMillis = conformanceNowMillis - conformanceMaxAgeMillis - 1
			},
			wantGateAdmit:      false,
			wantGateReason:     reconcile.ReasonStale,
			wantFeasible:       true,
			wantFeasibleReason: feasibility.ReasonOK,
			wantContractAdmit:  false,
		},
		{
			name: "measured margin shortfall rejects",
			mutate: func(card *model.Card) {
				card.MeasuredFreeMiB = conformanceRequestMemory
				card.MeasuredUsedMiB = conformanceCardMemory - conformanceRequestMemory
			},
			wantGateAdmit:      false,
			wantGateReason:     reconcile.ReasonMeasuredShortfall,
			wantFeasible:       true,
			wantFeasibleReason: feasibility.ReasonOK,
			wantContractAdmit:  false,
		},
		{
			name: "measured memory shortfall rejects",
			mutate: func(card *model.Card) {
				card.MeasuredFreeMiB = 1152
				card.MeasuredUsedMiB = conformanceCardMemory - 1152
			},
			wantGateAdmit:      false,
			wantGateReason:     reconcile.ReasonMeasuredShortfall,
			wantFeasible:       true,
			wantFeasibleReason: feasibility.ReasonOK,
			wantContractAdmit:  false,
		},
		{
			name: "declared memory shortfall rejected by feasibility",
			mutate: func(card *model.Card) {
				card.DeclaredFreeMiB = 1024
			},
			wantGateAdmit:      true,
			wantGateReason:     reconcile.ReasonOK,
			wantFeasible:       false,
			wantFeasibleReason: feasibility.ReasonDeclaredMemory,
			wantContractAdmit:  false,
		},
		{
			name: "declared slice shortfall rejected by feasibility",
			mutate: func(card *model.Card) {
				card.UsedSlices = conformanceCardSlices
			},
			wantGateAdmit:      true,
			wantGateReason:     reconcile.ReasonOK,
			wantFeasible:       false,
			wantFeasibleReason: feasibility.ReasonSlices,
			wantContractAdmit:  false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			card := conformanceCard()
			testCase.mutate(&card)

			gateDecision := gate.Check(pod, card)
			if gateDecision.Admit != testCase.wantGateAdmit || gateDecision.Reason != testCase.wantGateReason {
				t.Fatalf("gate decision = %+v, want admit=%v reason=%q", gateDecision, testCase.wantGateAdmit, testCase.wantGateReason)
			}
			fitDecision := checker.Check(pod, card)
			if fitDecision.Admit != testCase.wantFeasible || fitDecision.Reason != testCase.wantFeasibleReason {
				t.Fatalf("feasibility decision = %+v, want admit=%v reason=%q", fitDecision, testCase.wantFeasible, testCase.wantFeasibleReason)
			}
			contractAdmit := gateDecision.Admit && fitDecision.Admit
			if contractAdmit != testCase.wantContractAdmit {
				t.Fatalf("contract admission = %v, want %v", contractAdmit, testCase.wantContractAdmit)
			}
		})
	}
}

func TestActiveConformanceGateDisabledOverrideIsRefusedOnActivePath(t *testing.T) {
	if err := conformanceGate().ValidateActive(); err != nil {
		t.Fatalf("valid active gate rejected: %v", err)
	}
	cases := []struct {
		name string
		gate reconcile.Gate
	}{
		{
			name: "disabled gate",
			gate: reconcile.Gate{
				MarginMiB: conformanceMarginMiB, MaxAgeMillis: conformanceMaxAgeMillis,
				NowMillis: conformanceNowMillis, Disabled: true,
			},
		},
		{
			name: "zero maximum sample age",
			gate: reconcile.Gate{MarginMiB: conformanceMarginMiB, NowMillis: conformanceNowMillis},
		},
		{
			name: "negative margin",
			gate: reconcile.Gate{MarginMiB: -1, MaxAgeMillis: conformanceMaxAgeMillis, NowMillis: conformanceNowMillis},
		},
		{
			name: "negative declared maximum age",
			gate: reconcile.Gate{
				MarginMiB: conformanceMarginMiB, MaxAgeMillis: conformanceMaxAgeMillis,
				DeclaredMaxAgeMillis: -1, NowMillis: conformanceNowMillis,
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := testCase.gate.ValidateActive(); err == nil {
				t.Fatalf("ValidateActive accepted %+v", testCase.gate)
			}
		})
	}

	stale := conformanceCard()
	stale.Stale = true
	disabled := conformanceGate()
	disabled.NowMillis = conformanceNowMillis
	disabled.Disabled = true
	if decision := disabled.Check(conformancePod(), stale); !decision.Admit {
		t.Fatalf("expected legacy disabled gate to bypass staleness, got %+v", decision)
	}
}

func TestActiveConformanceScoreCannotOverrideGateOrFeasibility(t *testing.T) {
	gate := conformanceGate()
	checker := feasibility.Checker{}
	scorer := scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 1}}
	pod := conformancePod()

	marginShort := conformanceCard()
	marginShort.MeasuredFreeMiB = conformanceRequestMemory
	marginShort.MeasuredUsedMiB = conformanceCardMemory - conformanceRequestMemory
	score := scorer.Score(pod, marginShort)
	if score <= 0 {
		t.Fatalf("margin-short card score = %f, want > 0 to exercise override rejection", score)
	}
	gateDecision := gate.Check(pod, marginShort)
	if gateDecision.Admit || gateDecision.Reason != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("margin-short gate = %+v, want measured shortfall rejection", gateDecision)
	}
	fitDecision := checker.Check(pod, marginShort)
	if !fitDecision.Admit {
		t.Fatalf("margin-short feasibility = %+v, want admit so only the gate rejects", fitDecision)
	}
	if gateDecision.Admit && fitDecision.Admit {
		t.Fatal("score overrode a rejected gate decision")
	}

	declaredShort := conformanceCard()
	declaredShort.DeclaredFreeMiB = 1024
	if score := scorer.Score(pod, declaredShort); score != 0 {
		t.Fatalf("declared-short card score = %f, want 0", score)
	}
	gateDecision = gate.Check(pod, declaredShort)
	if !gateDecision.Admit {
		t.Fatalf("declared-short gate = %+v, want admit so feasibility rejects", gateDecision)
	}
	fitDecision = checker.Check(pod, declaredShort)
	if fitDecision.Admit || fitDecision.Reason != feasibility.ReasonDeclaredMemory {
		t.Fatalf("declared-short feasibility = %+v, want declared memory rejection", fitDecision)
	}
	if gateDecision.Admit && fitDecision.Admit {
		t.Fatal("score overrode a rejected feasibility decision")
	}
}
