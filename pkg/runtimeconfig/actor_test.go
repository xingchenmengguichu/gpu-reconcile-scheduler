package runtimeconfig

import (
	"errors"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func newActorTestStore(t *testing.T) *Store {
	t.Helper()
	return mustNewStore(t, State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	})
}

func TestUpdateRejectsInvalidActor(t *testing.T) {
	margin := int64(128)
	invalidActors := []string{
		"",
		" ",
		" ops",
		"ops ",
		"ops name",
		"ops\n",
		"ops\t",
		"ops\x00",
		"ops\x7f",
		"操作员",
		strings.Repeat("a", maxAuditActorBytes+1),
	}
	for _, actor := range invalidActors {
		t.Run(actorLabel(actor), func(t *testing.T) {
			store := newActorTestStore(t)
			if _, err := store.UpdateWithOptions(Patch{MarginMiB: &margin}, actor, 1, UpdateOptions{}); err == nil {
				t.Fatalf("UpdateWithOptions accepted invalid actor %q", actor)
			}
			if _, err := store.Update(Patch{MarginMiB: &margin}, actor, 1); err == nil {
				t.Fatalf("Update accepted invalid actor %q", actor)
			}
			snapshot := store.Snapshot()
			if snapshot.Revision != 1 || snapshot.MarginMiB != 512 {
				t.Fatalf("rejected actor changed state: %+v", snapshot)
			}
			if entries := store.Audit(); len(entries) != 0 {
				t.Fatalf("rejected actor appended audit entries: %+v", entries)
			}
		})
	}
}

func TestUpdateAcceptsBoundedPrintableActor(t *testing.T) {
	margin := int64(128)
	actors := []string{"admin", "ops", "team@example", "ops-1", strings.Repeat("a", maxAuditActorBytes)}
	for _, actor := range actors {
		t.Run(actorLabel(actor), func(t *testing.T) {
			store := newActorTestStore(t)
			if _, err := store.Update(Patch{MarginMiB: &margin}, actor, 1); err != nil {
				t.Fatalf("Update rejected actor %q: %v", actor, err)
			}
			entries := store.Audit()
			if len(entries) != 1 || entries[0].Actor != actor {
				t.Fatalf("audit entries = %+v, want actor %q", entries, actor)
			}
		})
	}
}

func TestRevisionConflictPrecedesActorValidation(t *testing.T) {
	store := newActorTestStore(t)
	stale := int64(7)
	margin := int64(128)
	_, err := store.UpdateWithOptions(Patch{MarginMiB: &margin}, "", 1, UpdateOptions{ExpectedRevision: &stale})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("error = %v, want revision conflict before actor validation", err)
	}
	if entries := store.Audit(); len(entries) != 0 {
		t.Fatalf("conflict appended audit entries: %+v", entries)
	}
}

func actorLabel(actor string) string {
	if actor == "" {
		return "empty"
	}
	var b strings.Builder
	for _, r := range actor {
		if r < 0x21 || r > 0x7e {
			b.WriteString("escaped")
			return b.String()
		}
	}
	if len(actor) > 16 {
		return "long-" + strings.Repeat("x", 8)
	}
	return actor
}
