package runtimeconfig

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestUpdate(t *testing.T) {
	store := New(State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
	margin := int64(256)
	enabled := false
	next, err := store.Update(Patch{MarginMiB: &margin, ReconcileEnabled: &enabled}, "operator", 1234)
	if err != nil {
		t.Fatal(err)
	}
	if next.MarginMiB != 256 || next.ReconcileEnabled || next.Revision != 2 {
		t.Fatalf("unexpected state: %+v", next)
	}
	audit := store.Audit()
	if len(audit) != 1 || audit[0].Actor != "operator" || audit[0].Revision != 2 {
		t.Fatalf("unexpected audit: %+v", audit)
	}
}

func TestUpdateRejectsInvalid(t *testing.T) {
	store := New(State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1},
	})
	negative := int64(-1)
	if _, err := store.Update(Patch{MarginMiB: &negative}, "operator", 1); err == nil {
		t.Fatal("expected a negative margin error")
	}
	zero := WeightsJSON{}
	if _, err := store.Update(Patch{Weights: &zero}, "operator", 1); err == nil {
		t.Fatal("expected a zero-weight error")
	}
	if _, err := store.Update(Patch{}, "operator", 1); err == nil {
		t.Fatal("expected an empty-patch error")
	}
	if got := store.Snapshot().Revision; got != 1 {
		t.Fatalf("revision = %d, want 1", got)
	}
}

func TestStateJSON(t *testing.T) {
	state := State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
		Revision:         3,
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["revision"] != float64(3) {
		t.Fatalf("revision missing: %s", data)
	}
	weights, ok := decoded["weights"].(map[string]any)
	if !ok || weights["interference"] != float64(1) {
		t.Fatalf("weights missing: %s", data)
	}
	var roundTrip State
	if err := json.Unmarshal(data, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.Weights.Packing != 0.5 || roundTrip.Revision != 3 || roundTrip.MarginMiB != 512 {
		t.Fatalf("state did not round-trip: %+v", roundTrip)
	}
}

func TestUpdateBoundariesAndPartialPreserve(t *testing.T) {
	store := New(State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
	zero := int64(0)
	next, err := store.Update(Patch{
		MarginMiB:    &zero,
		MaxAgeMillis: &zero,
		Weights:      &WeightsJSON{Interference: 0, Gap: 0, Packing: 0.25},
	}, "admin", 10)
	if err != nil {
		t.Fatal(err)
	}
	if next.Revision != 2 || next.MarginMiB != 0 || next.MaxAgeMillis != 0 || !next.ReconcileEnabled {
		t.Fatalf("unexpected state after boundary update: %+v", next)
	}
	if next.Weights.Interference != 0 || next.Weights.Gap != 0 || next.Weights.Packing != 0.25 {
		t.Fatalf("unexpected weights after boundary update: %+v", next.Weights)
	}

	margin := int64(64)
	next, err = store.Update(Patch{MarginMiB: &margin}, "admin", 20)
	if err != nil {
		t.Fatal(err)
	}
	if next.Revision != 3 || next.MarginMiB != 64 || next.MaxAgeMillis != 0 || !next.ReconcileEnabled {
		t.Fatalf("partial update did not preserve fields: %+v", next)
	}
	if next.Weights.Packing != 0.25 {
		t.Fatalf("partial update changed weights: %+v", next.Weights)
	}
	audit := store.Audit()
	if len(audit) != 2 {
		t.Fatalf("audit entries = %d, want 2", len(audit))
	}
	last := audit[1]
	if last.Actor != "admin" || last.Revision != 3 || last.AtMillis != 20 {
		t.Fatalf("unexpected last audit entry: %+v", last)
	}
	if len(last.Fields) != 1 || last.Fields[0] != "margin_mib" {
		t.Fatalf("audit fields = %v, want [margin_mib]", last.Fields)
	}

	// Audit copies must not let callers mutate the store's history.
	audit[1].Actor = "mutated"
	audit[1].Fields[0] = "mutated"
	fresh := store.Audit()
	if fresh[1].Actor != "admin" || fresh[1].Fields[0] != "margin_mib" {
		t.Fatalf("audit copy mutated stored entry: %+v", fresh[1])
	}
}

func TestUpdateRejectsMoreInvalidBoundaries(t *testing.T) {
	initial := State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	}
	negativeInt := int64(-1)
	negativeWeight := WeightsJSON{Interference: -0.01, Gap: 1, Packing: 1}
	nanWeight := WeightsJSON{Interference: math.NaN(), Gap: 1, Packing: 1}
	infWeight := WeightsJSON{Interference: math.Inf(1), Gap: 1, Packing: 1}
	overflowWeight := WeightsJSON{Interference: math.MaxFloat64, Gap: math.MaxFloat64, Packing: 1}
	cases := map[string]Patch{
		"negative max age":   {MaxAgeMillis: &negativeInt},
		"negative weight":    {Weights: &negativeWeight},
		"nan weight":         {Weights: &nanWeight},
		"infinite weight":    {Weights: &infWeight},
		"overflowing weight": {Weights: &overflowWeight},
	}
	for name, patch := range cases {
		t.Run(name, func(t *testing.T) {
			store := New(initial)
			if _, err := store.Update(patch, "admin", 1); err == nil {
				t.Fatal("expected validation error")
			}
			snapshot := store.Snapshot()
			if snapshot.Revision != 1 || snapshot.MarginMiB != initial.MarginMiB ||
				snapshot.MaxAgeMillis != initial.MaxAgeMillis ||
				snapshot.ReconcileEnabled != initial.ReconcileEnabled ||
				snapshot.Weights != initial.Weights {
				t.Fatalf("rejected update changed state: %+v", snapshot)
			}
			if entries := store.Audit(); len(entries) != 0 {
				t.Fatalf("rejected update appended audit entries: %+v", entries)
			}
		})
	}
}

func TestAuditRingKeepsLatestEntries(t *testing.T) {
	store := New(State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1},
	})
	for i := 0; i < 105; i++ {
		value := int64(i)
		if _, err := store.Update(Patch{MarginMiB: &value}, "admin", int64(i+1)); err != nil {
			t.Fatalf("update %d: %v", i, err)
		}
	}
	entries := store.Audit()
	if len(entries) != 100 {
		t.Fatalf("audit ring length = %d, want 100", len(entries))
	}
	if entries[0].Revision != 7 || entries[len(entries)-1].Revision != 106 {
		t.Fatalf("audit ring revisions = %d..%d, want 7..106", entries[0].Revision, entries[len(entries)-1].Revision)
	}
	if entries[0].AtMillis != 6 {
		t.Fatalf("oldest audit timestamp = %d, want 6", entries[0].AtMillis)
	}
}
