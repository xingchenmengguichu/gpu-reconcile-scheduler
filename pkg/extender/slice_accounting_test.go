package extender

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestExtenderMeasuredSliceAccountingFilter(t *testing.T) {
	h := NewHandler(reconcile.Gate{
		MarginMiB: 0, MaxAgeMillis: 1000, RequireSliceAccounting: true,
	}, metrics.New())
	h.now = func() int64 { return 1500 }
	if !h.standardGate().RequireSliceAccounting {
		t.Fatal("standardGate dropped RequireSliceAccounting")
	}
	if gate, err := h.gateForState(h.store.Snapshot(), 1500); err != nil || !gate.RequireSliceAccounting {
		t.Fatalf("gateForState = %+v, %v, want RequireSliceAccounting", gate, err)
	}
	mapped := toCard(protocol.Card{
		ID: "card-a", SliceCount: 4, MeasuredUsedSlices: 2, MeasuredSliceKnown: true,
	})
	if mapped.MeasuredUsedSlices != 2 || !mapped.MeasuredSliceKnown {
		t.Fatalf("toCard dropped measured slice fields: %+v", mapped)
	}
	if err := validateCard(protocol.Card{
		ID: "card-a", SliceCount: 4, MeasuredUsedSlices: 1, MeasuredSliceKnown: false,
	}); err == nil || !strings.Contains(err.Error(), "measured_slice_known=false") {
		t.Fatalf("validateCard inconsistent measured slice error = %v", err)
	}
	if err := validateCard(protocol.Card{
		ID: "card-a", SliceCount: 4, MeasuredUsedSlices: 5, MeasuredSliceKnown: true,
	}); err == nil || !strings.Contains(err.Error(), "measured slice") {
		t.Fatalf("validateCard over-capacity measured slice error = %v", err)
	}

	base := protocol.Card{
		ID: "card-a", Node: "node-a", Form: "timeslice", SliceCount: 4, UsedSlices: 0,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredAtMillis: 1400,
	}
	cases := []struct {
		name   string
		card   protocol.Card
		admit  bool
		reason string
	}{
		{
			name: "hidden occupancy rejects",
			card: func() protocol.Card {
				c := base
				c.MeasuredSliceKnown = true
				c.MeasuredUsedSlices = 4
				return c
			}(),
			admit: false, reason: reconcile.ReasonMeasuredSliceShortfall,
		},
		{
			name: "unknown measurement rejects",
			card: base, admit: false, reason: reconcile.ReasonMeasuredSliceUnknown,
		},
		{
			name: "known zero admits",
			card: func() protocol.Card {
				c := base
				c.MeasuredSliceKnown = true
				return c
			}(),
			admit: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(t, h.filter, protocol.FilterRequest{
				Pod:   protocol.Pod{ID: "pod-a", Slices: 1, MemoryMiB: 1024},
				Cards: []protocol.Card{tc.card},
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("filter code = %d body = %s", rec.Code, rec.Body.String())
			}
			var resp protocol.FilterResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if tc.admit {
				if len(resp.Cards) != 1 || resp.Cards[0] != "card-a" {
					t.Fatalf("filter response = %+v, want admitted", resp)
				}
			} else if len(resp.Cards) != 0 || resp.Reason != tc.reason {
				t.Fatalf("filter response = %+v, want reason %q", resp, tc.reason)
			}
		})
	}
}
