package reconcile

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestGateDeclaredFreshnessDefaultOff(t *testing.T) {
	gate := Gate{MarginMiB: 0, MaxAgeMillis: 5_000, NowMillis: 10_000}
	pod := model.Pod{MemoryMiB: 1024}
	cases := []struct {
		name     string
		declared int64
	}{
		{"missing declared timestamp", 0},
		{"negative declared timestamp", -1},
		{"future declared timestamp", 11_000},
		{"old declared timestamp", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := model.Card{
				ID: "card-0", Node: "node-a", MemoryMiB: 8192,
				DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
				MeasuredAtMillis: 9_000, DeclaredSampledAtMillis: tc.declared,
			}
			if decision := gate.Check(pod, card); !decision.Admit || decision.Reason != ReasonOK {
				t.Fatalf("default-off gate decision = %+v, want admit", decision)
			}
		})
	}
}

func TestGateDeclaredFreshnessEnabled(t *testing.T) {
	gate := Gate{MarginMiB: 0, DeclaredMaxAgeMillis: 1_000, NowMillis: 2_000}
	pod := model.Pod{MemoryMiB: 1024}
	base := model.Card{
		ID: "card-0", Node: "node-a", MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 1_900,
	}
	cases := []struct {
		name     string
		declared int64
		admit    bool
	}{
		{"fresh declared timestamp", 1_500, true},
		{"declared timestamp at threshold", 1_000, true},
		{"declared timestamp older than threshold", 999, false},
		{"future declared timestamp", 2_001, false},
		{"missing declared timestamp", 0, false},
		{"negative declared timestamp", -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := base
			card.DeclaredSampledAtMillis = tc.declared
			decision := gate.Check(pod, card)
			if decision.Admit != tc.admit {
				t.Fatalf("decision = %+v, want admit=%v", decision, tc.admit)
			}
			if !tc.admit && decision.Reason != ReasonDeclaredStale {
				t.Fatalf("reason = %q, want %q", decision.Reason, ReasonDeclaredStale)
			}
		})
	}
	if ReasonDeclaredStale != "declared_stale" {
		t.Fatalf("ReasonDeclaredStale = %q, want declared_stale", ReasonDeclaredStale)
	}
}

func TestGateDeclaredFreshnessRequiresClock(t *testing.T) {
	gate := Gate{MarginMiB: 0, DeclaredMaxAgeMillis: 1_000, NowMillis: 0}
	card := model.Card{
		ID: "card-0", Node: "node-a", MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 1_900, DeclaredSampledAtMillis: 1_500,
	}
	decision := gate.Check(model.Pod{MemoryMiB: 1024}, card)
	if decision.Admit || decision.Reason != ReasonDeclaredStale {
		t.Fatalf("missing scheduling clock decision = %+v, want declared_stale", decision)
	}
}

func TestGateDeclaredFreshnessKeepsMeasuredChecks(t *testing.T) {
	gate := Gate{MarginMiB: 512, MaxAgeMillis: 1_000, DeclaredMaxAgeMillis: 1_000, NowMillis: 2_000}
	pod := model.Pod{MemoryMiB: 1024}
	base := model.Card{
		ID: "card-0", Node: "node-a", MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 1_900, DeclaredSampledAtMillis: 1_900,
	}
	if decision := gate.Check(pod, base); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("fresh card decision = %+v, want admit", decision)
	}

	stale := base
	stale.Stale = true
	if decision := gate.Check(pod, stale); decision.Admit || decision.Reason != ReasonStale {
		t.Fatalf("stale flag decision = %+v, want stale_telemetry", decision)
	}

	oldMeasured := base
	oldMeasured.MeasuredAtMillis = 500
	if decision := gate.Check(pod, oldMeasured); decision.Admit || decision.Reason != ReasonStale {
		t.Fatalf("old measured decision = %+v, want stale_telemetry", decision)
	}

	futureMeasured := base
	futureMeasured.MeasuredAtMillis = 2_001
	if decision := gate.Check(pod, futureMeasured); decision.Admit || decision.Reason != ReasonStale {
		t.Fatalf("future measured decision = %+v, want stale_telemetry", decision)
	}

	shortfall := base
	shortfall.MeasuredFreeMiB = 1_000
	if decision := gate.Check(pod, shortfall); decision.Admit || decision.Reason != ReasonMeasuredShortfall {
		t.Fatalf("measured shortfall decision = %+v, want measured_shortfall", decision)
	}

	oldDeclared := base
	oldDeclared.DeclaredSampledAtMillis = 500
	if decision := gate.Check(pod, oldDeclared); decision.Admit || decision.Reason != ReasonDeclaredStale {
		t.Fatalf("old declared decision = %+v, want declared_stale", decision)
	}

	disabled := gate
	disabled.Disabled = true
	if decision := disabled.Check(pod, oldDeclared); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("disabled gate decision = %+v, want admit", decision)
	}
}

func TestGateDeclaredFreshnessDoesNotOverflowClockArithmetic(t *testing.T) {
	max := int64(math.MaxInt64)
	gate := Gate{MarginMiB: 0, DeclaredMaxAgeMillis: max, NowMillis: max}
	card := model.Card{
		ID: "card-0", Node: "node-a", MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: max, DeclaredSampledAtMillis: 1,
	}
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, card); !decision.Admit {
		t.Fatalf("maximum clock arithmetic decision = %+v, want admit", decision)
	}
	card.DeclaredSampledAtMillis = max
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, card); !decision.Admit {
		t.Fatalf("maximum declared timestamp decision = %+v, want admit", decision)
	}
}

func TestGateDeclaredFreshnessKeepsMonotonicity(t *testing.T) {
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	base := model.Card{
		ID: "card-1", Node: "node-a", SliceCount: 8, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 2048,
		MeasuredAtMillis: 900, DeclaredSampledAtMillis: 900,
	}
	gate := Gate{MaxAgeMillis: 1_000, DeclaredMaxAgeMillis: 1_000, NowMillis: 1_000}
	for _, measured := range []int64{0, 512, 1024, 1536, 2048, 4096} {
		card := base
		card.MeasuredFreeMiB = measured
		rejected := false
		for _, margin := range []int64{0, 64, 128, 256, 512, 1024, 2048} {
			g := gate
			g.MarginMiB = margin
			admit := g.Check(pod, card).Admit
			if rejected && admit {
				t.Fatalf("measured %d: rejected at a smaller margin but admitted at margin %d", measured, margin)
			}
			if !admit {
				rejected = true
			}
		}
	}
}

func TestGateDeclaredFreshnessSkipsStaticCapacity(t *testing.T) {
	gate := Gate{MarginMiB: 0, DeclaredMaxAgeMillis: 1_000, NowMillis: 2_000}
	base := model.Card{
		ID: "card-0", Node: "node-a", MemoryMiB: 8192,
		DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1_900,
	}
	static := base
	static.DeclaredSource = model.DeclaredSourceStaticCapacity
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, static); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("static capacity decision = %+v, want admit without allocator freshness", decision)
	}

	allocator := base
	allocator.DeclaredSource = model.DeclaredSourceAllocator
	allocator.AllocatorID = "alloc-a"
	allocator.AllocatorEpoch = 2
	allocator.AllocatorSequence = 7
	allocator.DeclaredSampledAtMillis = 1_500
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, allocator); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("fresh allocator decision = %+v, want admit", decision)
	}
	allocator.DeclaredSampledAtMillis = 900
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, allocator); decision.Admit || decision.Reason != ReasonDeclaredStale {
		t.Fatalf("stale allocator decision = %+v, want declared_stale", decision)
	}

	staticTimestamp := static
	staticTimestamp.DeclaredSampledAtMillis = 1_900
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, staticTimestamp); decision.Admit || decision.Reason != ReasonDeclaredStale {
		t.Fatalf("static with timestamp decision = %+v, want declared_stale", decision)
	}
	allocatorMissing := base
	allocatorMissing.DeclaredSource = model.DeclaredSourceAllocator
	allocatorMissing.AllocatorID = "alloc-a"
	allocatorMissing.AllocatorEpoch = 2
	allocatorMissing.AllocatorSequence = 7
	if decision := gate.Check(model.Pod{MemoryMiB: 1024}, allocatorMissing); decision.Admit || decision.Reason != ReasonDeclaredStale {
		t.Fatalf("allocator missing timestamp decision = %+v, want declared_stale", decision)
	}
}
