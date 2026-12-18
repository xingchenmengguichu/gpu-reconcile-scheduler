package feasibility

import (
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestFits(t *testing.T) {
	checker := Checker{}
	card := model.Card{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 4096}
	cases := []struct {
		name string
		pod  model.Pod
		want bool
	}{
		{"fits", model.Pod{Slices: 1, MemoryMiB: 2048}, true},
		{"too many slices", model.Pod{Slices: 5, MemoryMiB: 1024}, false},
		{"too much memory", model.Pod{Slices: 1, MemoryMiB: 4097}, false},
	}
	for _, tc := range cases {
		if got := checker.Fits(tc.pod, card); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFitsRejectsNegativeRequest(t *testing.T) {
	checker := Checker{}
	card := model.Card{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	if decision := checker.Check(model.Pod{Slices: -1, MemoryMiB: 1024}, card); decision.Admit || decision.Reason != ReasonInvalidRequest {
		t.Fatalf("negative slices: %+v", decision)
	}
	if decision := checker.Check(model.Pod{Slices: 1, MemoryMiB: -1}, card); decision.Admit || decision.Reason != ReasonInvalidRequest {
		t.Fatalf("negative memory: %+v", decision)
	}
}

func TestFitsRejectsStale(t *testing.T) {
	checker := Checker{}
	card := model.Card{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, Stale: true}
	if checker.Fits(model.Pod{Slices: 1, MemoryMiB: 1024}, card) {
		t.Fatal("stale card must not be feasible")
	}
}

func TestFormPolicyValidate(t *testing.T) {
	for _, policy := range []FormPolicy{"", FormPolicyLegacy, FormPolicyStrict} {
		if err := policy.Validate(); err != nil {
			t.Fatalf("policy %q rejected: %v", policy, err)
		}
	}
	for _, policy := range []FormPolicy{"bogus", "STRICT", " strict"} {
		if err := policy.Validate(); err == nil {
			t.Fatalf("policy %q accepted", policy)
		}
	}
}

func TestLegacyFormPolicyParity(t *testing.T) {
	whole := model.Card{ID: "whole", Form: model.FormWhole, SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	second := model.Card{ID: "second", Form: model.FormVGPU, SliceCount: 4, UsedSlices: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	empty := model.Card{ID: "empty", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	cases := []struct {
		pod  model.Pod
		card model.Card
	}{
		{model.Pod{Slices: 3, MemoryMiB: 4096}, whole},
		{model.Pod{Slices: 3, MemoryMiB: 8192}, second},
		{model.Pod{Slices: 1, MemoryMiB: 1024}, empty},
		{model.Pod{Slices: -1, MemoryMiB: 1024}, whole},
	}
	for i, tc := range cases {
		want := (Checker{}).Check(tc.pod, tc.card)
		got := (Checker{FormPolicy: FormPolicyLegacy}).Check(tc.pod, tc.card)
		if got != want {
			t.Fatalf("case %d: legacy decision %+v, want %+v", i, got, want)
		}
	}
}

func TestStrictFormPolicyTable(t *testing.T) {
	whole := model.Card{ID: "whole", Form: model.FormWhole, SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	vgpu := model.Card{ID: "vgpu", Form: model.FormVGPU, SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	timeslice := model.Card{ID: "ts", Form: model.FormTimeSlice, SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}
	shared := model.Card{ID: "shared", Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 2, MemoryMiB: 8192, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096}
	secondWhole := model.Card{ID: "second-whole", Form: model.FormWhole, SliceCount: 4, UsedSlices: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	secondVGPU := model.Card{ID: "second-vgpu", Form: model.FormVGPU, SliceCount: 4, UsedSlices: 0, MemoryMiB: 8192, DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096}
	emptyForm := model.Card{ID: "empty-form", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	unknownForm := model.Card{ID: "unknown", Form: model.Form("mig"), SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	zeroCapacity := model.Card{ID: "zero", Form: model.FormWhole, SliceCount: 0, MemoryMiB: 0, DeclaredFreeMiB: 0}
	zeroMemory := model.Card{ID: "zero-memory", Form: model.FormVGPU, SliceCount: 1, MemoryMiB: 0, DeclaredFreeMiB: 0}
	stale := model.Card{ID: "stale", Form: model.FormWhole, SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, Stale: true}

	cases := []struct {
		name   string
		pod    model.Pod
		card   model.Card
		admit  bool
		reason string
	}{
		{"whole full card", model.Pod{Slices: 4, MemoryMiB: 8192}, whole, true, ReasonOK},
		{"vgpu full card", model.Pod{Slices: 4, MemoryMiB: 8192}, vgpu, true, ReasonOK},
		{"whole full slices partial memory", model.Pod{Slices: 4, MemoryMiB: 4096}, whole, true, ReasonOK},
		{"vgpu full slices partial memory", model.Pod{Slices: 4, MemoryMiB: 2048}, vgpu, true, ReasonOK},
		{"whole zero slices bypass", model.Pod{Slices: 0, MemoryMiB: 8192}, whole, false, ReasonFormPolicy},
		{"whole zero memory request", model.Pod{Slices: 4, MemoryMiB: 0}, whole, false, ReasonFormPolicy},
		{"whole request exceeds card memory", model.Pod{Slices: 4, MemoryMiB: 8193}, whole, false, ReasonFormPolicy},
		{"whole partial slices", model.Pod{Slices: 3, MemoryMiB: 8192}, whole, false, ReasonFormPolicy},
		{"whole partial slices and memory", model.Pod{Slices: 3, MemoryMiB: 4096}, whole, false, ReasonFormPolicy},
		{"vgpu partial request", model.Pod{Slices: 1, MemoryMiB: 1024}, vgpu, false, ReasonFormPolicy},
		{"whole second lease with remaining slices", model.Pod{Slices: 3, MemoryMiB: 8192}, secondWhole, false, ReasonFormPolicy},
		{"vgpu non-empty declared counters", model.Pod{Slices: 4, MemoryMiB: 8192}, secondVGPU, false, ReasonFormPolicy},
		{"timeslice full card", model.Pod{Slices: 4, MemoryMiB: 8192}, timeslice, true, ReasonOK},
		{"timeslice partial sharing", model.Pod{Slices: 2, MemoryMiB: 4096}, shared, true, ReasonOK},
		{"timeslice capacity unchanged", model.Pod{Slices: 3, MemoryMiB: 4096}, shared, false, ReasonSlices},
		{"timeslice memory unchanged", model.Pod{Slices: 1, MemoryMiB: 4097}, shared, false, ReasonDeclaredMemory},
		{"empty form rejected", model.Pod{Slices: 1, MemoryMiB: 1024}, emptyForm, false, ReasonFormPolicy},
		{"unknown form rejected", model.Pod{Slices: 4, MemoryMiB: 8192}, unknownForm, false, ReasonFormPolicy},
		{"zero capacity rejected", model.Pod{}, zeroCapacity, false, ReasonFormPolicy},
		{"zero memory rejected", model.Pod{Slices: 1, MemoryMiB: 0}, zeroMemory, false, ReasonFormPolicy},
		{"stale remains stale", model.Pod{Slices: 4, MemoryMiB: 8192}, stale, false, ReasonStale},
		{"negative request remains invalid", model.Pod{Slices: -1, MemoryMiB: 8192}, whole, false, ReasonInvalidRequest},
	}
	checker := Checker{FormPolicy: FormPolicyStrict}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checker.Check(tc.pod, tc.card)
			if got.Admit != tc.admit || got.Reason != tc.reason {
				t.Fatalf("decision = %+v, want admit=%v reason=%q", got, tc.admit, tc.reason)
			}
		})
	}
}

func TestStrictFullCardFormFitsRealMeasuredSplitWithMargin(t *testing.T) {
	// Real cards can reserve memory outside the schedulable total: measured
	// free+used is below the nominal card memory. With a positive gate margin,
	// an exact nominal-memory request cannot fit even though the form matches.
	card := model.Card{
		ID: "whole-real", Node: "node-a", Form: model.FormWhole, SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 7000, MeasuredUsedMiB: 900,
		MeasuredAtMillis: 1_000,
	}
	checker := Checker{FormPolicy: FormPolicyStrict}
	gate := reconcile.Gate{MarginMiB: 512, MaxAgeMillis: 5_000, NowMillis: 2_000}

	partial := model.Pod{ID: "pod-partial", Slices: 4, MemoryMiB: 6_400}
	if decision := checker.Check(partial, card); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("strict form rejected a full-slice partial-memory request: %+v", decision)
	}
	if decision := gate.Check(partial, card); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("gate rejected a request within measured free minus margin: %+v", decision)
	}

	nominal := model.Pod{ID: "pod-nominal", Slices: 4, MemoryMiB: 8192}
	if decision := checker.Check(nominal, card); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("strict form rejected a nominal full-slice request within card memory: %+v", decision)
	}
	if decision := gate.Check(nominal, card); decision.Admit || decision.Reason != reconcile.ReasonMeasuredShortfall {
		t.Fatalf("gate accepted a nominal request above measured free minus margin: %+v", decision)
	}

	tooBig := model.Pod{ID: "pod-too-big", Slices: 4, MemoryMiB: 8193}
	if decision := checker.Check(tooBig, card); decision.Admit || decision.Reason != ReasonFormPolicy {
		t.Fatalf("strict form accepted a request above card memory: %+v", decision)
	}
}

func TestInvalidFormPolicyFailsClosed(t *testing.T) {
	card := model.Card{ID: "card-0", Form: model.FormTimeSlice, SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192}
	decision := (Checker{FormPolicy: FormPolicy("bogus")}).Check(model.Pod{Slices: 1, MemoryMiB: 1024}, card)
	if decision.Admit || decision.Reason != ReasonFormPolicy {
		t.Fatalf("invalid policy decision = %+v, want form_policy rejection", decision)
	}
}
