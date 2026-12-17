package admission

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func writeSnapshot(t *testing.T, path string, sampledAt int64, cards ...map[string]any) {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"sampled_at_millis": sampledAt,
		"cards":             cards,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func snapshotCard(id, node string) map[string]any {
	return map[string]any{
		"id": id, "node": node, "slice_count": 4, "used_slices": 0,
		"memory_mib": 4096, "free_mib": 2048, "used_mib": 2048,
		"declared_free_mib": 2048,
	}
}

func TestSnapshotCardSourceLoadsFileAndDirectory(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.json")
	writeSnapshot(t, first, 1000, snapshotCard("card-a", "node-a"))
	cards, err := (SnapshotCardSource{Path: first}).Cards(1500)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].ID != "card-a" || cards[0].Node != "node-a" {
		t.Fatalf("single-file cards = %+v", cards)
	}

	second := filepath.Join(dir, "b.json")
	writeSnapshot(t, second, 1000, snapshotCard("card-b", "node-b"))
	cards, err = (SnapshotCardSource{Dir: dir}).Cards(1500)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 {
		t.Fatalf("directory cards = %+v, want two", cards)
	}

	duplicate := filepath.Join(t.TempDir(), "dup.json")
	writeSnapshot(t, duplicate, 1000, snapshotCard("card-a", "node-a"))
	dupDir := t.TempDir()
	writeSnapshot(t, filepath.Join(dupDir, "one.json"), 1000, snapshotCard("card-a", "node-a"))
	writeSnapshot(t, filepath.Join(dupDir, "two.json"), 1000, snapshotCard("card-a", "node-b"))
	if _, err := (SnapshotCardSource{Path: duplicate}).Cards(1500); err != nil {
		t.Fatalf("single duplicate fixture failed to load: %v", err)
	}
	if _, err := (SnapshotCardSource{Dir: dupDir}).Cards(1500); err == nil {
		t.Fatal("duplicate card IDs across files were accepted")
	}

	if _, err := (SnapshotCardSource{}).Cards(1500); err == nil {
		t.Fatal("empty source configuration was accepted")
	}
	if _, err := (SnapshotCardSource{Path: first, Dir: dir}).Cards(1500); err == nil {
		t.Fatal("both path and directory were accepted")
	}
	emptyDir := t.TempDir()
	if _, err := (SnapshotCardSource{Dir: emptyDir}).Cards(1500); err == nil {
		t.Fatal("empty snapshot directory was accepted")
	}
	missingNode := filepath.Join(dir, "missing-node.json")
	writeSnapshot(t, missingNode, 1000, snapshotCard("card-c", ""))
	if _, err := (SnapshotCardSource{Path: missingNode}).Cards(1500); err == nil {
		t.Fatal("card without a node was accepted")
	}
}

func TestSnapshotCardSourceMergesNodeQualifiedIndexes(t *testing.T) {
	dir := t.TempDir()
	writeSnapshot(t, filepath.Join(dir, "node-a.json"), 1000, snapshotCard("node-a/card-0", "node-a"))
	writeSnapshot(t, filepath.Join(dir, "node-b.json"), 1000, snapshotCard("node-b/card-0", "node-b"))
	cards, err := (SnapshotCardSource{Dir: dir}).Cards(1500)
	if err != nil {
		t.Fatalf("merge node-qualified snapshots: %v", err)
	}
	if len(cards) != 2 || cards[0].Node != "node-a" || cards[1].Node != "node-b" {
		t.Fatalf("merged node cards = %+v, want both nodes", cards)
	}
}

func TestAdmissionTrustedSnapshotAndSequentialCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeSnapshot(t, path, 1000, snapshotCard("card-a", "node-a"))
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: SnapshotCardSource{Path: path},
		Now:   func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()

	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, CardID: "card-a", Node: "node-a",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("snapshot admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	// The second request reuses the same snapshot. The first lease postdates the
	// sample, so the remaining measured free memory is 1024 MiB; 2048 MiB must
	// fail rather than overcommit the snapshot.
	rec = doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-2", Slices: 1, MemoryMiB: 2048}, CardID: "card-a", Node: "node-a",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("post-snapshot overcommit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	// A caller-supplied card body is rejected when a trusted source is active.
	legacy := snapshotCard("card-a", "node-a")
	rec = doJSON(t, mux, http.MethodPost, "/admit", map[string]any{
		"pod":  protocol.Pod{ID: "pod-3", Slices: 1, MemoryMiB: 1024},
		"card": legacy,
	}, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("request card with trusted source code = %d, want 400", rec.Code)
	}
	rec = doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-4", Slices: 1, MemoryMiB: 1024}, CardID: "card-missing", Node: "node-a",
	}, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown card code = %d, want 404", rec.Code)
	}
}

func TestAdmissionConcurrentCapacityUsesAtomicCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	writeSnapshot(t, path, 1000, snapshotCard("card-a", "node-a"))
	bodies := [][]byte{}
	for _, memory := range []int64{1024, 2048} {
		body, err := json.Marshal(AdmitRequest{
			Pod:    protocol.Pod{ID: "pod-" + string(rune('a'+len(bodies))), Slices: 1, MemoryMiB: memory},
			CardID: "card-a", Node: "node-a",
		})
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, body)
	}
	for i := 0; i < 8; i++ {
		store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
		if err != nil {
			t.Fatal(err)
		}
		handler, err := NewHandler(Config{
			Store: store,
			Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
			Cards: SnapshotCardSource{Path: path},
			Now:   func() int64 { return 1500 },
		})
		if err != nil {
			t.Fatal(err)
		}
		mux := handler.Mux()
		start := make(chan struct{})
		codes := make(chan int, 2)
		var wg sync.WaitGroup
		for _, body := range bodies {
			wg.Add(1)
			go func(body []byte) {
				defer wg.Done()
				<-start
				req := httptest.NewRequest(http.MethodPost, "/admit", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				codes <- rec.Code
			}(body)
		}
		close(start)
		wg.Wait()
		close(codes)
		ok, conflict := 0, 0
		for code := range codes {
			switch code {
			case http.StatusOK:
				ok++
			case http.StatusConflict:
				conflict++
			default:
				t.Fatalf("iteration %d unexpected status %d", i, code)
			}
		}
		if ok != 1 || conflict != 1 {
			t.Fatalf("iteration %d: ok=%d conflict=%d, want one each", i, ok, conflict)
		}
	}
}

func TestNewHandlerRequiresCardSource(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewHandler(Config{Store: store}); err == nil {
		t.Fatal("handler accepted neither a card source nor explicit request-card mode")
	}
}
