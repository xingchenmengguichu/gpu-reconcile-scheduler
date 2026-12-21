package reconcile

import (
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestGateRequireSliceAccounting(t *testing.T) {
	gate := Gate{
		MarginMiB: 0, MaxAgeMillis: 1000, NowMillis: 2000,
		RequireSliceAccounting: true,
	}
	base := model.Card{
		ID: "card-a", Node: "node-a", SliceCount: 4,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
		MeasuredAtMillis: 1900,
	}
	pod := model.Pod{ID: "pod-a", Slices: 1, MemoryMiB: 1024}
	cases := []struct {
		name   string
		card   model.Card
		pod    model.Pod
		admit  bool
		reason string
	}{
		{
			name: "unknown measurement fails closed",
			card: base, pod: pod, admit: false, reason: ReasonMeasuredSliceUnknown,
		},
		{
			name: "known zero admits",
			card: func() model.Card {
				c := base
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 0
				return c
			}(),
			pod: model.Pod{ID: "pod-full", Slices: 4, MemoryMiB: 1024}, admit: true, reason: ReasonOK,
		},
		{
			name: "within measured slices admits",
			card: func() model.Card {
				c := base
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 2
				return c
			}(),
			pod: model.Pod{ID: "pod-two", Slices: 2, MemoryMiB: 1024}, admit: true, reason: ReasonOK,
		},
		{
			name: "hidden occupancy blocks",
			card: func() model.Card {
				c := base
				c.UsedSlices = 0
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 4
				return c
			}(),
			pod: pod, admit: false, reason: ReasonMeasuredSliceShortfall,
		},
		{
			name: "measured used exceeds capacity",
			card: func() model.Card {
				c := base
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 5
				return c
			}(),
			pod: model.Pod{ID: "pod-zero", Slices: 0, MemoryMiB: 0}, admit: false, reason: ReasonMeasuredSliceInvalid,
		},
		{
			name: "negative measured used",
			card: func() model.Card {
				c := base
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = -1
				return c
			}(),
			pod: pod, admit: false, reason: ReasonMeasuredSliceInvalid,
		},
		{
			name: "negative slice count",
			card: func() model.Card {
				c := base
				c.SliceCount = -1
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 0
				return c
			}(),
			pod: pod, admit: false, reason: ReasonMeasuredSliceInvalid,
		},
		{
			name: "unknown carrying nonzero measurement is invalid",
			card: func() model.Card {
				c := base
				c.MeasuredSliceKnown = false
				c.MeasuredUsedSlices = 1
				return c
			}(),
			pod: pod, admit: false, reason: ReasonMeasuredSliceUnknown,
		},
		{
			name: "pod request plus measured used exceeds capacity",
			card: func() model.Card {
				c := base
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 3
				return c
			}(),
			pod: model.Pod{ID: "pod-two", Slices: 2, MemoryMiB: 1024}, admit: false, reason: ReasonMeasuredSliceShortfall,
		},
		{
			name: "extreme pod slices do not overflow",
			card: func() model.Card {
				c := base
				c.SliceCount = math.MaxInt
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 1
				return c
			}(),
			pod: model.Pod{ID: "pod-max", Slices: math.MaxInt, MemoryMiB: 1024}, admit: false, reason: ReasonMeasuredSliceShortfall,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := gate.Check(tc.pod, tc.card)
			if decision.Admit != tc.admit || decision.Reason != tc.reason {
				t.Fatalf("Check = %+v, want admit=%v reason=%q", decision, tc.admit, tc.reason)
			}
		})
	}

	// Default-off behavior is unchanged for legacy unknown cards.
	legacy := gate
	legacy.RequireSliceAccounting = false
	if decision := legacy.Check(pod, base); !decision.Admit || decision.Reason != ReasonOK {
		t.Fatalf("legacy gate = %+v, want admit", decision)
	}

	// The slice check composes with existing freshness checks.
	stale := base
	stale.Stale = true
	if decision := gate.Check(pod, stale); decision.Admit || decision.Reason != ReasonStale {
		t.Fatalf("stale card with slice accounting = %+v, want stale", decision)
	}
}
