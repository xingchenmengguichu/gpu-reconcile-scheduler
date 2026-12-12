package runtimeconfig

import (
	"encoding/json"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func TestUpdate(t *testing.T) {
	store := New(State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5},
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
		Weights:          scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5},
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
	if roundTrip.Weights.Fragmentation != 0.5 || roundTrip.Revision != 3 || roundTrip.MarginMiB != 512 {
		t.Fatalf("state did not round-trip: %+v", roundTrip)
	}
}
