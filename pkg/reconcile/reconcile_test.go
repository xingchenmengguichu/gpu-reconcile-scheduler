package reconcile

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestGate(t *testing.T) {
	gate := Gate{MarginMiB: 512}
	card := model.Card{ID: "card-0", MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096}

	cases := []struct {
		name string
		pod  model.Pod
		want bool
	}{
		{"exact request with margin", model.Pod{MemoryMiB: 4096}, false},
		{"request below measured minus margin", model.Pod{MemoryMiB: 3072}, true},
		{"request above measured", model.Pod{MemoryMiB: 5000}, false},
	}
	for _, tc := range cases {
		if got := gate.Check(tc.pod, card).Admit; got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestGateRejectsStale(t *testing.T) {
	gate := Gate{MarginMiB: 512}
	card := model.Card{ID: "card-0", MemoryMiB: 8192, MeasuredFreeMiB: 8192, Stale: true}
	if gate.Check(model.Pod{MemoryMiB: 1024}, card).Admit {
		t.Fatal("stale telemetry must be rejected")
	}
}

func TestGateRejectsOldSample(t *testing.T) {
	gate := Gate{MarginMiB: 512, MaxAgeMillis: 10_000, NowMillis: 20_000}
	pod := model.Pod{MemoryMiB: 1024}
	old := model.Card{ID: "old", MemoryMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 5_000}
	if gate.Check(pod, old).Admit {
		t.Fatal("sample older than max age must be rejected")
	}
	fresh := model.Card{ID: "fresh", MemoryMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 15_000}
	if !gate.Check(pod, fresh).Admit {
		t.Fatal("fresh sample must be admitted")
	}
	unknown := model.Card{ID: "unknown", MemoryMiB: 8192, MeasuredFreeMiB: 8192}
	if gate.Check(pod, unknown).Admit {
		t.Fatal("a card without a sample timestamp must be rejected when the age check is on")
	}
}

func TestGateRejectsFutureSample(t *testing.T) {
	gate := Gate{MarginMiB: 512, MaxAgeMillis: 10_000, NowMillis: 10_000}
	card := model.Card{ID: "future", MemoryMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 11_000}
	decision := gate.Check(model.Pod{MemoryMiB: 1024}, card)
	if decision.Admit || decision.Reason != ReasonStale {
		t.Fatalf("future sample should be stale: %+v", decision)
	}
}

func TestGateRejectsInvalidRequest(t *testing.T) {
	gate := Gate{MarginMiB: 512, MaxAgeMillis: 10_000, NowMillis: 10_000}
	card := model.Card{ID: "card-0", MemoryMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 10_000}
	if decision := gate.Check(model.Pod{Slices: -1, MemoryMiB: 1024}, card); decision.Reason != ReasonInvalidRequest {
		t.Fatalf("negative slices: %+v", decision)
	}
	if decision := gate.Check(model.Pod{MemoryMiB: -1}, card); decision.Reason != ReasonInvalidRequest {
		t.Fatalf("negative memory: %+v", decision)
	}
	if decision := (Gate{MarginMiB: -1, MaxAgeMillis: 10_000, NowMillis: 10_000}).Check(model.Pod{MemoryMiB: 1024}, card); decision.Reason != ReasonInvalidRequest {
		t.Fatalf("negative margin: %+v", decision)
	}
}

func TestGateRejectsMissingClockWithAgeCheck(t *testing.T) {
	gate := Gate{MarginMiB: 512, MaxAgeMillis: 10_000}
	card := model.Card{ID: "card-0", MemoryMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 10_000}
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, card); decision.Admit {
		t.Fatalf("missing scheduling clock should reject with age check: %+v", decision)
	}
}

// TestGateDoesNotCompareChannels pins the current negative claim: admission
// uses the measured channel only. A declared value below the request does not
// reject a card whose measured value covers it, and a declared value above the
// request does not admit a card whose measured value is short.
func TestGateDoesNotCompareChannels(t *testing.T) {
	gate := Gate{MarginMiB: 0, MaxAgeMillis: 10_000, NowMillis: 10_000}
	pod := model.Pod{MemoryMiB: 4096}

	declaredShort := model.Card{
		ID: "declared-short", MemoryMiB: 8192,
		DeclaredFreeMiB: 1024, MeasuredFreeMiB: 8192, MeasuredAtMillis: 10_000,
	}
	if decision := gate.Check(pod, declaredShort); !decision.Admit {
		t.Fatalf("gate should not reject on declared alone: %+v", decision)
	}

	declaredLong := model.Card{
		ID: "declared-long", MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 1024, MeasuredAtMillis: 10_000,
	}
	if decision := gate.Check(pod, declaredLong); decision.Admit {
		t.Fatalf("gate should reject on measured alone: %+v", decision)
	}
}

func TestGateDisabledAdmits(t *testing.T) {
	gate := Gate{MarginMiB: 512, MaxAgeMillis: 10_000, NowMillis: 20_000, Disabled: true}
	card := model.Card{ID: "stale", MemoryMiB: 8192, MeasuredFreeMiB: 0, Stale: true}
	decision := gate.Check(model.Pod{MemoryMiB: 4096}, card)
	if !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("disabled gate should admit: %+v", decision)
	}
}

func TestGateExtremeMarginAndFreeValuesDoNotOverflow(t *testing.T) {
	max := int64(math.MaxInt64)
	card := model.Card{
		ID: "card-0", MemoryMiB: max, DeclaredFreeMiB: max,
		MeasuredFreeMiB: max, MeasuredAtMillis: 1,
	}
	gate := Gate{MarginMiB: max, MaxAgeMillis: max, NowMillis: max}
	if decision := gate.Check(model.Pod{MemoryMiB: 0}, card); !decision.Admit {
		t.Fatalf("max free minus max margin should admit a zero request: %+v", decision)
	}
	if decision := gate.Check(model.Pod{MemoryMiB: 1}, card); decision.Admit || decision.Reason != ReasonMeasuredShortfall {
		t.Fatalf("max free minus max margin should reject a positive request: %+v", decision)
	}

	empty := model.Card{ID: "card-empty", MemoryMiB: max, MeasuredFreeMiB: 0, MeasuredAtMillis: 1}
	if decision := gate.Check(model.Pod{MemoryMiB: 0}, empty); decision.Admit || decision.Reason != ReasonMeasuredShortfall {
		t.Fatalf("zero free minus max margin must not wrap to positive: %+v", decision)
	}

	noMargin := Gate{}
	if decision := noMargin.Check(model.Pod{MemoryMiB: max}, card); !decision.Admit {
		t.Fatalf("max measured free should admit a max request at zero margin: %+v", decision)
	}
}
