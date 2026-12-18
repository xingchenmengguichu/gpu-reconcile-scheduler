package runtimeconfig

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func mustNewStore(t *testing.T, initial State) *Store {
	t.Helper()
	store, err := New(initial)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return store
}

func TestUpdate(t *testing.T) {
	store := mustNewStore(t, State{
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
	store := mustNewStore(t, State{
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
	store := mustNewStore(t, State{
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
			store := mustNewStore(t, initial)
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

func TestUpdateWithOptionsRevisionConflict(t *testing.T) {
	store := mustNewStore(t, State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
	expected := int64(1)
	next, err := store.UpdateWithOptions(
		Patch{MarginMiB: int64Ptr(256)},
		"operator",
		10,
		UpdateOptions{ExpectedRevision: &expected, Reason: "  lower margin\nfor test  "},
	)
	if err != nil {
		t.Fatal(err)
	}
	if next.Revision != 2 || next.MarginMiB != 256 {
		t.Fatalf("unexpected state: %+v", next)
	}
	entries := store.Audit()
	if len(entries) != 1 || entries[0].Reason != "lower margin for test" {
		t.Fatalf("unexpected audit reason: %+v", entries)
	}
	if len(entries[0].Changes) != 1 {
		t.Fatalf("audit changes = %+v, want one change", entries[0].Changes)
	}
	change := entries[0].Changes[0]
	if change.Field != "margin_mib" || change.Old != int64(512) || change.New != int64(256) {
		t.Fatalf("unexpected audit change: %+v", change)
	}

	// Stale precondition: no mutation, no audit entry, sentinel error.
	stale := int64(1)
	_, err = store.UpdateWithOptions(Patch{MarginMiB: int64Ptr(128)}, "operator", 20, UpdateOptions{ExpectedRevision: &stale})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("err = %v, want ErrRevisionConflict", err)
	}
	if got := store.Snapshot(); got.Revision != 2 || got.MarginMiB != 256 {
		t.Fatalf("conflict changed state: %+v", got)
	}
	if got := len(store.Audit()); got != 1 {
		t.Fatalf("conflict appended audit entry: %d entries", got)
	}

	// Matching precondition continues from the current revision.
	current := int64(2)
	next, err = store.UpdateWithOptions(Patch{ReconcileEnabled: boolPtr(false)}, "operator", 30, UpdateOptions{ExpectedRevision: &current})
	if err != nil {
		t.Fatal(err)
	}
	if next.Revision != 3 || next.ReconcileEnabled {
		t.Fatalf("unexpected state after matching precondition: %+v", next)
	}
	entries = store.Audit()
	if len(entries) != 2 || len(entries[1].Changes) != 1 {
		t.Fatalf("unexpected audit entries: %+v", entries)
	}
	if entries[1].Changes[0].Field != "reconcile_enabled" || entries[1].Changes[0].Old != true || entries[1].Changes[0].New != false {
		t.Fatalf("unexpected reconcile change: %+v", entries[1].Changes[0])
	}
}

func TestUpdateAuditChangesOnlyForChangedValues(t *testing.T) {
	store := mustNewStore(t, State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
	// A patch that repeats current values still lists the field, but records no
	// old/new change because nothing changed.
	sameMargin := int64(512)
	if _, err := store.Update(Patch{MarginMiB: &sameMargin}, "admin", 1); err != nil {
		t.Fatal(err)
	}
	entry := store.Audit()[0]
	if len(entry.Fields) != 1 || entry.Fields[0] != "margin_mib" {
		t.Fatalf("fields = %v, want [margin_mib]", entry.Fields)
	}
	if len(entry.Changes) != 0 {
		t.Fatalf("unchanged value recorded change: %+v", entry.Changes)
	}

	newWeights := WeightsJSON{Interference: 2, Gap: 1, Packing: 0.5}
	if _, err := store.Update(Patch{Weights: &newWeights}, "admin", 2); err != nil {
		t.Fatal(err)
	}
	entry = store.Audit()[1]
	if len(entry.Changes) != 1 || entry.Changes[0].Field != "weights" {
		t.Fatalf("unexpected weight changes: %+v", entry.Changes)
	}
	oldWeights, ok := entry.Changes[0].Old.(WeightsJSON)
	if !ok || oldWeights != (WeightsJSON{Interference: 1, Gap: 1, Packing: 0.5}) {
		t.Fatalf("unexpected old weights: %#v", entry.Changes[0].Old)
	}
	gotNew, ok := entry.Changes[0].New.(WeightsJSON)
	if !ok || gotNew != newWeights {
		t.Fatalf("unexpected new weights: %#v", entry.Changes[0].New)
	}

	// Audit copies must not let callers mutate prior change slices.
	audit := store.Audit()
	audit[1].Changes[0].Field = "mutated"
	if fresh := store.Audit(); fresh[1].Changes[0].Field != "weights" {
		t.Fatalf("audit change copy mutated stored entry: %+v", fresh[1].Changes)
	}
}

func TestAuditReasonIsBounded(t *testing.T) {
	store := mustNewStore(t, State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
	long := strings.Repeat("é", 150) + "\x00\x07tail"
	if _, err := store.UpdateWithOptions(Patch{MarginMiB: int64Ptr(1)}, "admin", 1, UpdateOptions{Reason: long}); err != nil {
		t.Fatal(err)
	}
	reason := store.Audit()[0].Reason
	if len(reason) > maxAuditReasonBytes {
		t.Fatalf("reason length = %d bytes, want <= %d", len(reason), maxAuditReasonBytes)
	}
	if strings.ContainsAny(reason, "\x00\x07\n") {
		t.Fatalf("reason kept control characters: %q", reason)
	}
	if !strings.HasPrefix(reason, "é") {
		t.Fatalf("reason = %q, want UTF-8 prefix preserved", reason)
	}
}

func TestConcurrentUpdatesRespectPrecondition(t *testing.T) {
	store := mustNewStore(t, State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
	expected := int64(1)
	const workers = 32
	var wg sync.WaitGroup
	results := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(value int64) {
			defer wg.Done()
			<-start
			_, err := store.UpdateWithOptions(
				Patch{MarginMiB: &value},
				"worker",
				value,
				UpdateOptions{ExpectedRevision: &expected},
			)
			results <- err
		}(int64(i))
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	conflicts := 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrRevisionConflict):
			conflicts++
		default:
			t.Fatalf("unexpected update error: %v", err)
		}
	}
	if successes != 1 || conflicts != workers-1 {
		t.Fatalf("successes = %d, conflicts = %d, want 1 and %d", successes, conflicts, workers-1)
	}
	if got := store.Snapshot().Revision; got != 2 {
		t.Fatalf("revision = %d, want 2", got)
	}
	if got := len(store.Audit()); got != 1 {
		t.Fatalf("audit entries = %d, want 1", got)
	}
}

func TestConcurrentUpdatesSerializable(t *testing.T) {
	store := mustNewStore(t, State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
	const workers = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, workers)
	for i := 1; i <= workers; i++ {
		wg.Add(1)
		go func(value int64) {
			defer wg.Done()
			<-start
			_, err := store.Update(Patch{MarginMiB: &value}, "worker", value)
			errs <- err
		}(int64(i))
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("unexpected update error: %v", err)
		}
	}
	if got := store.Snapshot().Revision; got != workers+1 {
		t.Fatalf("revision = %d, want %d", got, workers+1)
	}
	entries := store.Audit()
	if len(entries) != workers {
		t.Fatalf("audit entries = %d, want %d", len(entries), workers)
	}
	for i, entry := range entries {
		if entry.Revision != int64(i+2) {
			t.Fatalf("audit[%d].Revision = %d, want %d", i, entry.Revision, i+2)
		}
		if len(entry.Changes) != 1 || entry.Changes[0].Field != "margin_mib" {
			t.Fatalf("audit[%d].Changes = %+v, want one margin change", i, entry.Changes)
		}
	}
}

func int64Ptr(value int64) *int64 { return &value }

func boolPtr(value bool) *bool { return &value }

func TestAuditRingKeepsLatestEntries(t *testing.T) {
	store := mustNewStore(t, State{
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

func TestNewValidatesInitialState(t *testing.T) {
	valid := State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1},
	}
	store, err := New(valid)
	if err != nil {
		t.Fatalf("New valid: %v", err)
	}
	if store.Snapshot().Revision != 1 {
		t.Fatalf("initial revision = %d, want 1", store.Snapshot().Revision)
	}
	cases := map[string]State{
		"negative margin":  {MarginMiB: -1, Weights: scoring.Weights{Interference: 1}},
		"negative max age": {MaxAgeMillis: -1, Weights: scoring.Weights{Interference: 1}},
		"zero weights":     {Weights: scoring.Weights{}},
		"nan weight":       {Weights: scoring.Weights{Interference: math.NaN()}},
		"infinite weight":  {Weights: scoring.Weights{Interference: math.Inf(1)}},
		"overflowing sum":  {Weights: scoring.Weights{Interference: math.MaxFloat64, Gap: math.MaxFloat64}},
		"negative weight":  {Weights: scoring.Weights{Interference: -1, Gap: 2}},
	}
	for name, initial := range cases {
		t.Run(name, func(t *testing.T) {
			store, err := New(initial)
			if err == nil || store != nil {
				t.Fatalf("New accepted invalid initial state: store=%v err=%v", store, err)
			}
		})
	}
}
