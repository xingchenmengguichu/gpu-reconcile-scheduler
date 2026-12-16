package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAdmissionCreateReplayAfterCompactionConflicts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	req := AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-compact", Slices: 1, MemoryMiB: 1024},
		Card:      testCard(),
		RequestID: "compact-create",
	}
	rec := doJSON(t, mux, http.MethodPost, "/admit", req, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete code = %d, body = %s", rec.Code, rec.Body.String())
	}
	removed, err := store.Compact(2000)
	if err != nil || removed != 1 {
		t.Fatalf("compact removed=%d err=%v", removed, err)
	}
	rec = doJSON(t, mux, http.MethodPost, "/admit", req, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "compacted lease") {
		t.Fatalf("replay after compaction code = %d, body = %s", rec.Code, rec.Body.String())
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Leases) != 0 {
		t.Fatalf("compaction retry created leases: %+v", snap.Leases)
	}
}
