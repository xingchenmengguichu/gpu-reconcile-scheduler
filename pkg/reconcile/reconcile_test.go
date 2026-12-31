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

func TestGateReasonPrecedence(t *testing.T) {
	baseGate := Gate{
		MarginMiB: 128, MaxAgeMillis: 1_000, DeclaredMaxAgeMillis: 500,
		NowMillis: 2_000, RequireSliceAccounting: true,
	}
	baseCard := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 4,
		MeasuredSliceKnown: true, MeasuredUsedSlices: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 2_000, DeclaredSampledAtMillis: 2_000,
	}
	basePod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1_024}
	withCard := func(change func(*model.Card)) model.Card {
		card := baseCard
		change(&card)
		return card
	}
	withPod := func(change func(*model.Pod)) model.Pod {
		pod := basePod
		change(&pod)
		return pod
	}
	withGate := func(change func(*Gate)) Gate {
		gate := baseGate
		change(&gate)
		return gate
	}

	cases := []struct {
		name       string
		gate       Gate
		pod        model.Pod
		card       model.Card
		wantAdmit  bool
		wantReason string
	}{
		{
			name: "valid baseline admits", gate: baseGate, pod: basePod, card: baseCard,
			wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name:       "invalid request beats stale telemetry",
			gate:       baseGate,
			pod:        withPod(func(p *model.Pod) { p.Slices = -1 }),
			card:       withCard(func(c *model.Card) { c.Stale = true }),
			wantReason: ReasonInvalidRequest,
		},
		{
			name:       "invalid request beats future sample",
			gate:       baseGate,
			pod:        withPod(func(p *model.Pod) { p.MemoryMiB = -1 }),
			card:       withCard(func(c *model.Card) { c.MeasuredAtMillis = 2_001 }),
			wantReason: ReasonInvalidRequest,
		},
		{
			name:       "negative clock is invalid before stale telemetry",
			gate:       withGate(func(g *Gate) { g.NowMillis = -1 }),
			pod:        basePod,
			card:       withCard(func(c *model.Card) { c.Stale = true }),
			wantReason: ReasonInvalidRequest,
		},
		{
			name: "stale flag beats declared provenance",
			gate: baseGate,
			pod:  basePod,
			card: withCard(func(c *model.Card) {
				c.Stale = true
				c.DeclaredSource = "unknown"
			}),
			wantReason: ReasonStale,
		},
		{
			name: "future sample beats declared provenance",
			gate: baseGate,
			pod:  basePod,
			card: withCard(func(c *model.Card) {
				c.MeasuredAtMillis = 2_001
				c.DeclaredSource = "unknown"
			}),
			wantReason: ReasonStale,
		},
		{
			name: "old sample beats declared freshness",
			gate: baseGate,
			pod:  basePod,
			card: withCard(func(c *model.Card) {
				c.MeasuredAtMillis = 500
				c.DeclaredSampledAtMillis = 0
			}),
			wantReason: ReasonStale,
		},
		{
			name:       "missing clock beats declared freshness",
			gate:       withGate(func(g *Gate) { g.NowMillis = 0 }),
			pod:        basePod,
			card:       withCard(func(c *model.Card) { c.DeclaredSource = "unknown" }),
			wantReason: ReasonStale,
		},
		{
			name: "declared provenance beats slice accounting",
			gate: baseGate,
			pod:  basePod,
			card: withCard(func(c *model.Card) {
				c.DeclaredSource = "unknown"
				c.MeasuredSliceKnown = false
			}),
			wantReason: ReasonDeclaredStale,
		},
		{
			name: "declared freshness beats slice accounting",
			gate: baseGate,
			pod:  basePod,
			card: withCard(func(c *model.Card) {
				c.DeclaredSampledAtMillis = 1
				c.MeasuredSliceKnown = false
			}),
			wantReason: ReasonDeclaredStale,
		},
		{
			name: "slice unknown beats invalid and shortfall",
			gate: baseGate,
			pod:  withPod(func(p *model.Pod) { p.Slices = 10 }),
			card: withCard(func(c *model.Card) {
				c.MeasuredSliceKnown = false
				c.MeasuredUsedSlices = 99
			}),
			wantReason: ReasonMeasuredSliceUnknown,
		},
		{
			name: "slice invalid beats shortfall",
			gate: baseGate,
			pod:  withPod(func(p *model.Pod) { p.Slices = 10 }),
			card: withCard(func(c *model.Card) {
				c.MeasuredUsedSlices = 5
			}),
			wantReason: ReasonMeasuredSliceInvalid,
		},
		{
			name: "slice shortfall beats memory shortfall",
			gate: baseGate,
			pod:  withPod(func(p *model.Pod) { p.Slices = 1 }),
			card: withCard(func(c *model.Card) {
				c.MeasuredUsedSlices = 4
				c.MeasuredFreeMiB = 0
			}),
			wantReason: ReasonMeasuredSliceShortfall,
		},
		{
			name: "memory shortfall is the final rejection",
			gate: baseGate,
			pod:  basePod,
			card: withCard(func(c *model.Card) {
				c.MeasuredFreeMiB = 1_151
			}),
			wantReason: ReasonMeasuredShortfall,
		},
		{
			name:      "disabled gate admits before validation",
			gate:      withGate(func(g *Gate) { g.Disabled = true }),
			pod:       withPod(func(p *model.Pod) { p.Slices = -1 }),
			card:      withCard(func(c *model.Card) { c.Stale = true }),
			wantAdmit: true, wantReason: ReasonOK,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := tc.gate.Check(tc.pod, tc.card)
			if decision.Admit != tc.wantAdmit || decision.Reason != tc.wantReason {
				t.Fatalf("Check = %+v, want admit=%v reason=%q", decision, tc.wantAdmit, tc.wantReason)
			}
		})
	}
}

func TestGateMeasuredFreshnessBoundaries(t *testing.T) {
	baseCard := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 1_024,
		MeasuredAtMillis: 1_000,
	}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1_024}
	withMeasuredAt := func(value int64) model.Card {
		card := baseCard
		card.MeasuredAtMillis = value
		return card
	}

	cases := []struct {
		name       string
		gate       Gate
		card       model.Card
		wantAdmit  bool
		wantReason string
	}{
		{
			name: "sample exactly at max age", gate: Gate{MaxAgeMillis: 1_000, NowMillis: 2_000},
			card: baseCard, wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "sample one millisecond older than max age", gate: Gate{MaxAgeMillis: 1_000, NowMillis: 2_001},
			card: baseCard, wantReason: ReasonStale,
		},
		{
			name: "sample at decision clock", gate: Gate{MaxAgeMillis: 1_000, NowMillis: 1_000},
			card: baseCard, wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "sample one millisecond in the future", gate: Gate{MaxAgeMillis: 1_000, NowMillis: 999},
			card: baseCard, wantReason: ReasonStale,
		},
		{
			name: "missing sample timestamp with age check", gate: Gate{MaxAgeMillis: 1_000, NowMillis: 2_000},
			card: withMeasuredAt(0), wantReason: ReasonStale,
		},
		{
			name: "missing decision clock with age check", gate: Gate{MaxAgeMillis: 1_000, NowMillis: 0},
			card: baseCard, wantReason: ReasonStale,
		},
		{
			name: "negative decision clock is invalid", gate: Gate{MaxAgeMillis: 1_000, NowMillis: -1},
			card: baseCard, wantReason: ReasonInvalidRequest,
		},
		{
			name: "future sample is stale even with age check disabled", gate: Gate{MaxAgeMillis: 0, NowMillis: 2_000},
			card: withMeasuredAt(2_001), wantReason: ReasonStale,
		},
		{
			name: "zero clock admits when age check is disabled", gate: Gate{},
			card: baseCard, wantAdmit: true, wantReason: ReasonOK,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := tc.gate.Check(pod, tc.card)
			if decision.Admit != tc.wantAdmit || decision.Reason != tc.wantReason {
				t.Fatalf("Check = %+v, want admit=%v reason=%q", decision, tc.wantAdmit, tc.wantReason)
			}
		})
	}
}

func TestGateDeclaredFreshnessBoundaries(t *testing.T) {
	baseCard := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 2_000, DeclaredSampledAtMillis: 2_000,
	}
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1_024}
	withDeclared := func(change func(*model.Card)) model.Card {
		card := baseCard
		change(&card)
		return card
	}
	gate := Gate{MaxAgeMillis: 2_000, DeclaredMaxAgeMillis: 1_000, NowMillis: 3_000}

	cases := []struct {
		name       string
		gate       Gate
		card       model.Card
		wantAdmit  bool
		wantReason string
	}{
		{
			name: "declared timestamp exactly at max age", gate: gate, card: baseCard,
			wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "declared timestamp one millisecond older than max age", gate: gate,
			card:       withDeclared(func(c *model.Card) { c.DeclaredSampledAtMillis = 1_999 }),
			wantReason: ReasonDeclaredStale,
		},
		{
			name: "declared timestamp at decision clock", gate: gate,
			card:      withDeclared(func(c *model.Card) { c.DeclaredSampledAtMillis = 3_000 }),
			wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "declared timestamp in the future", gate: gate,
			card:       withDeclared(func(c *model.Card) { c.DeclaredSampledAtMillis = 3_001 }),
			wantReason: ReasonDeclaredStale,
		},
		{
			name: "missing declared timestamp", gate: gate,
			card:       withDeclared(func(c *model.Card) { c.DeclaredSampledAtMillis = 0 }),
			wantReason: ReasonDeclaredStale,
		},
		{
			name: "negative declared timestamp", gate: gate,
			card:       withDeclared(func(c *model.Card) { c.DeclaredSampledAtMillis = -1 }),
			wantReason: ReasonDeclaredStale,
		},
		{
			name: "declared freshness requires decision clock",
			gate: Gate{DeclaredMaxAgeMillis: 1_000, NowMillis: 0},
			card: baseCard, wantReason: ReasonDeclaredStale,
		},
		{
			name: "static capacity skips declared freshness",
			gate: gate,
			card: withDeclared(func(c *model.Card) {
				c.DeclaredSource = model.DeclaredSourceStaticCapacity
				c.DeclaredSampledAtMillis = 0
			}),
			wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "static capacity rejects a declared timestamp",
			gate: gate,
			card: withDeclared(func(c *model.Card) {
				c.DeclaredSource = model.DeclaredSourceStaticCapacity
			}),
			wantReason: ReasonDeclaredStale,
		},
		{
			name:       "unknown declared source fails closed",
			gate:       Gate{MaxAgeMillis: 2_000, NowMillis: 3_000},
			card:       withDeclared(func(c *model.Card) { c.DeclaredSource = "unknown" }),
			wantReason: ReasonDeclaredStale,
		},
		{
			name: "allocator metadata requires allocator source",
			gate: Gate{MaxAgeMillis: 2_000, NowMillis: 3_000},
			card: withDeclared(func(c *model.Card) {
				c.AllocatorID = "allocator-a"
				c.AllocatorEpoch = 1
				c.AllocatorSequence = 1
			}),
			wantReason: ReasonDeclaredStale,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := tc.gate.Check(pod, tc.card)
			if decision.Admit != tc.wantAdmit || decision.Reason != tc.wantReason {
				t.Fatalf("Check = %+v, want admit=%v reason=%q", decision, tc.wantAdmit, tc.wantReason)
			}
		})
	}
}

func TestGateMemoryHeadroomBoundaries(t *testing.T) {
	pod := model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1_024}
	card := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 2_048,
		MeasuredAtMillis: 1_000,
	}
	gate := Gate{MarginMiB: 1_024, MaxAgeMillis: 1_000, NowMillis: 1_000}

	if decision := gate.Check(pod, card); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("exact headroom decision = %+v, want admit", decision)
	}
	larger := pod
	larger.MemoryMiB++
	if decision := gate.Check(larger, card); decision.Admit || decision.Reason != ReasonMeasuredShortfall {
		t.Fatalf("one MiB over headroom decision = %+v, want measured_shortfall", decision)
	}

	tight := card
	tight.MeasuredFreeMiB = pod.MemoryMiB
	if decision := (Gate{MaxAgeMillis: 1_000, NowMillis: 1_000}).Check(pod, tight); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("zero margin exact fit decision = %+v, want admit", decision)
	}
}

func TestGateSliceAccountingBoundaries(t *testing.T) {
	base := model.Card{
		ID: "card-0", Node: "node-a", SliceCount: 4,
		MeasuredSliceKnown: true, MeasuredUsedSlices: 2,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 1_000,
	}
	gate := Gate{
		MaxAgeMillis: 1_000, NowMillis: 1_000, RequireSliceAccounting: true,
	}
	withCard := func(change func(*model.Card)) model.Card {
		card := base
		change(&card)
		return card
	}
	pod := model.Pod{ID: "pod-0", Slices: 2, MemoryMiB: 1_024}
	cases := []struct {
		name       string
		card       model.Card
		pod        model.Pod
		wantAdmit  bool
		wantReason string
	}{
		{
			name: "request equals remaining measured slices", card: base, pod: pod,
			wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "request exceeds remaining measured slices by one", card: base,
			pod:        model.Pod{ID: "pod-1", Slices: 3, MemoryMiB: 1_024},
			wantReason: ReasonMeasuredSliceShortfall,
		},
		{
			name: "zero slice capacity admits a zero-slice request",
			card: withCard(func(c *model.Card) {
				c.SliceCount = 0
				c.MeasuredUsedSlices = 0
			}),
			pod:       model.Pod{ID: "pod-0", Slices: 0, MemoryMiB: 1_024},
			wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "maximum slice values do not overflow",
			card: withCard(func(c *model.Card) {
				c.SliceCount = int(^uint(0) >> 1)
				c.MeasuredUsedSlices = c.SliceCount
			}),
			pod:       model.Pod{ID: "pod-0", Slices: 0, MemoryMiB: 1_024},
			wantAdmit: true, wantReason: ReasonOK,
		},
		{
			name: "maximum used slices reject one requested slice",
			card: withCard(func(c *model.Card) {
				c.SliceCount = int(^uint(0) >> 1)
				c.MeasuredUsedSlices = c.SliceCount
			}),
			pod:        model.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1_024},
			wantReason: ReasonMeasuredSliceShortfall,
		},
		{
			name: "maximum request against one used slice does not overflow",
			card: withCard(func(c *model.Card) {
				c.SliceCount = int(^uint(0) >> 1)
				c.MeasuredUsedSlices = 1
			}),
			pod:        model.Pod{ID: "pod-0", Slices: int(^uint(0) >> 1), MemoryMiB: 1_024},
			wantReason: ReasonMeasuredSliceShortfall,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := gate.Check(tc.pod, tc.card)
			if decision.Admit != tc.wantAdmit || decision.Reason != tc.wantReason {
				t.Fatalf("Check = %+v, want admit=%v reason=%q", decision, tc.wantAdmit, tc.wantReason)
			}
		})
	}
}
