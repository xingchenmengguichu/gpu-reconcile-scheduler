package lease

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestCompactTombstoneReplaysAsRequestCompacted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := testCard()
	pod := model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	created, replayed, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "req-1", Caller: "caller-a"})
	if err != nil || replayed {
		t.Fatalf("create = %+v replayed=%v err=%v", created, replayed, err)
	}
	if _, err := store.CompleteAs(created.ID, "caller-a", 1200); err != nil {
		t.Fatal(err)
	}
	removed, err := store.Compact(2000)
	if err != nil || removed != 1 {
		t.Fatalf("compact removed=%d err=%v", removed, err)
	}
	_, _, replayErr := store.AdmitWithOptions(pod, placement, card, 2500, CreateOptions{RequestID: "req-1", Caller: "caller-a"})
	if !errors.Is(replayErr, ErrRequestCompacted) {
		t.Fatalf("replay after compaction err = %v, want ErrRequestCompacted", replayErr)
	}
	var compacted *RequestCompactedError
	if !errors.As(replayErr, &compacted) || compacted.LeaseID != created.ID || compacted.RequestID != "req-1" || compacted.State != model.LeaseReleased {
		t.Fatalf("replay after compaction error = %#v, want RequestCompactedError for lease %q", replayErr, created.ID)
	}
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 2500, CreateOptions{RequestID: "req-1", Caller: "caller-b"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other-caller replay err = %v, want ErrForbidden", err)
	}
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 2500, CreateOptions{RequestID: "req-1", Caller: "default", Admin: true}); !errors.Is(err, ErrRequestCompacted) {
		t.Fatalf("admin replay err = %v, want ErrRequestCompacted", err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Leases) != 0 {
		t.Fatalf("compaction left leases: %+v", snap.Leases)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.AdmitWithOptions(pod, placement, card, 2600, CreateOptions{RequestID: "req-1", Caller: "caller-a"}); !errors.Is(err, ErrRequestCompacted) {
		t.Fatalf("replay after reopen err = %v, want ErrRequestCompacted", err)
	}
	next, _, err := reopened.AdmitWithOptions(
		model.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		placement, card, 2700, CreateOptions{RequestID: "req-2", Caller: "caller-a"},
	)
	if err != nil || next.ID == "" {
		t.Fatalf("new request after compaction = %+v err=%v", next, err)
	}
}

func TestCompactTombstoneRetentionPrunesAfterWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := testCard()
	pod := model.Pod{ID: "pod-retain", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	created, _, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "retain-req"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(created.ID, 1200); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.CompactWithOptions(2000, CompactOptions{NowMillis: 3000, TombstoneRetentionMillis: 1000}); err != nil || removed != 1 {
		t.Fatalf("compact removed=%d err=%v", removed, err)
	}
	rev := store.Revision()
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 3500, CreateOptions{RequestID: "retain-req"}); !errors.Is(err, ErrRequestCompacted) {
		t.Fatalf("tombstone disappeared early: %v", err)
	}
	if removed, err := store.CompactWithOptions(2000, CompactOptions{NowMillis: 4000, TombstoneRetentionMillis: 1000}); err != nil || removed != 0 {
		t.Fatalf("boundary prune removed=%d err=%v", removed, err)
	}
	if store.Revision() != rev {
		t.Fatalf("boundary prune changed revision %d -> %d", rev, store.Revision())
	}
	if _, _, err := store.AdmitWithOptions(pod, placement, card, 4000, CreateOptions{RequestID: "retain-req"}); !errors.Is(err, ErrRequestCompacted) {
		t.Fatalf("boundary tombstone disappeared: %v", err)
	}
	if removed, err := store.CompactWithOptions(2000, CompactOptions{NowMillis: 4001, TombstoneRetentionMillis: 1000}); err != nil || removed != 0 {
		t.Fatalf("prune removed=%d err=%v", removed, err)
	}
	if store.Revision() == rev {
		t.Fatal("tombstone-only prune did not advance revision")
	}
	if recreated, _, err := store.AdmitWithOptions(pod, placement, card, 4100, CreateOptions{RequestID: "retain-req"}); err != nil || recreated.ID == "" {
		t.Fatalf("request after tombstone retention = %+v err=%v", recreated, err)
	}
}

func TestTombstoneSurvivesSaveTakeoverAndBackupRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	card := testCard()
	pod := model.Pod{ID: "pod-save", Slices: 1, MemoryMiB: 1024}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	created, _, err := store.AdmitWithOptions(pod, placement, card, 1000, CreateOptions{RequestID: "save-req"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(created.ID, 1200); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Compact(2000); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Takeover(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.AdmitWithOptions(pod, placement, card, 3000, CreateOptions{RequestID: "save-req"}); !errors.Is(err, ErrRequestCompacted) {
		t.Fatalf("tombstone after save/takeover err = %v, want ErrRequestCompacted", err)
	}
}

func TestOpenStoreRejectsInvalidTombstones(t *testing.T) {
	for name, data := range map[string]string{
		"duplicate":    `{"version":1,"leases":[],"request_tombstones":[{"request_id":"r","lease_id":"l1","state":"released"},{"request_id":"r","lease_id":"l2","state":"released"}]}`,
		"live overlap": `{"version":1,"leases":[{"id":"l1","pod_id":"p","request_id":"r","state":"active"}],"request_tombstones":[{"request_id":"r","lease_id":"l2","state":"released"}]}`,
		"nonterminal":  `{"version":1,"leases":[],"request_tombstones":[{"request_id":"r","lease_id":"l1","state":"active"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "leases.json")
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenStore(path); err == nil {
				t.Fatal("OpenStore accepted invalid tombstones")
			}
		})
	}
}
