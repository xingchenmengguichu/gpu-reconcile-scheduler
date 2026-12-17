package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestAdmissionTransitionRequestIDIdempotency(t *testing.T) {
	handler, path := newTestHandler(t, "secret")
	mux := handler.Mux()
	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, Card: testCard(), RequestID: "create-1",
	}, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	revision := handler.store.Revision()
	complete := LeaseIDRequest{LeaseID: admitted.Lease.ID, RequestID: "complete-1"}
	rec = doJSON(t, mux, http.MethodPost, "/complete", complete, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var completed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Replayed || completed.Lease.State != "released" {
		t.Fatalf("complete response = %+v", completed)
	}
	if handler.store.Revision() != revision+1 {
		t.Fatalf("revision after complete = %d, want %d", handler.store.Revision(), revision+1)
	}
	rec = doJSON(t, mux, http.MethodPost, "/complete", complete, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete replay code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.ID != admitted.Lease.ID || replayed.Lease.EndMillis != completed.Lease.EndMillis {
		t.Fatalf("complete replay response = %+v", replayed)
	}
	if handler.store.Revision() != revision+1 {
		t.Fatalf("replay changed revision to %d, want %d", handler.store.Revision(), revision+1)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/abort", LeaseIDRequest{LeaseID: admitted.Lease.ID, RequestID: "complete-1"}, "secret"); rec.Code != http.StatusConflict {
		t.Fatalf("same request_id different transition code = %d, want 409", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID, RequestID: "contains space"}, "secret"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid transition request_id code = %d, want 400", rec.Code)
	}

	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := reopened.Manager().Get(admitted.Lease.ID)
	if !ok || persisted.State != "released" || persisted.LastTransition != "complete" || persisted.LastTransitionRequestID != "complete-1" {
		t.Fatalf("persisted lease = %+v ok=%v", persisted, ok)
	}
}

func TestAdmissionReserveActivateReplayAndAudit(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(t.TempDir(), "events.jsonl")
	audit, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1500)
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             "secret",
		Audit:             audit,
		Now:               func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, Card: testCard(), RequestID: "create-pending",
	}, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	now = 1600
	activate := LeaseIDRequest{LeaseID: reserved.Lease.ID, RequestID: "activate-1"}
	if rec := doJSON(t, mux, http.MethodPost, "/activate", activate, "secret"); rec.Code != http.StatusOK {
		t.Fatalf("activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, mux, http.MethodPost, "/activate", activate, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("activate replay code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.State != "active" {
		t.Fatalf("activate replay = %+v", replayed)
	}
	now = 1700
	rec = doJSON(t, mux, http.MethodPost, "/heartbeat", LeaseIDRequest{LeaseID: reserved.Lease.ID, RequestID: "hb-1"}, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat code = %d, body = %s", rec.Code, rec.Body.String())
	}
	now = 1800
	rec = doJSON(t, mux, http.MethodPost, "/heartbeat", LeaseIDRequest{LeaseID: reserved.Lease.ID, RequestID: "hb-1"}, "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat replay code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var heartbeat LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &heartbeat); err != nil {
		t.Fatal(err)
	}
	if !heartbeat.Replayed || heartbeat.Lease.LastActiveMillis != 1700 {
		t.Fatalf("heartbeat replay = %+v", heartbeat)
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := ReadAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	replays := 0
	for _, event := range events {
		if event.Outcome == "replay" {
			replays++
			if event.RequestID == "" {
				t.Fatalf("replay audit event missing request_id: %+v", event)
			}
		}
	}
	if replays != 2 {
		t.Fatalf("replay audit events = %d, want 2: %+v", replays, events)
	}
}
