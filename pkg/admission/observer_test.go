package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newActiveObserverHandler(t *testing.T, now *int64) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	handler, err := NewActiveHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards:                source,
		Callers:              activeOwnerObserverCallers(),
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return *now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	return handler, store
}

func activeReservedLease(t *testing.T, handler *Handler, podID, podUID, requestID string) LeaseResponse {
	t.Helper()
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: requestID,
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reserve = %d %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/bind", BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: podUID, RequestID: requestID + "-bind",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner bind = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: requestID + "-activate",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner activate = %d %s", rec.Code, rec.Body.String())
	}
	return reserved
}

func TestActiveHandlerRequiresEvidenceObserverForTerminalEvidence(t *testing.T) {
	now := int64(1500)
	handler, store := newActiveObserverHandler(t, &now)
	reserved := activeReservedLease(t, handler, "pod-observer", "pod-uid-observer", "create-observer")
	evidence := activeCompleteEvidence(reserved.Lease.ID, "pod-uid-observer", "card-a", "node-a", 1500)
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-owner",
		TerminalEvidence: &evidence,
	}, "owner-token")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "evidence observer") {
		t.Fatalf("owner self-attested complete = %d %s, want 403 observer requirement", rec.Code, rec.Body.String())
	}
	if _, ok := store.TerminalEvidenceFor(reserved.Lease.ID); ok {
		t.Fatal("owner self-attestation persisted terminal evidence")
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-observer",
		TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("observer complete = %d %s", rec.Code, rec.Body.String())
	}
	stored, ok := store.TerminalEvidenceFor(reserved.Lease.ID)
	if !ok || stored.ObservedBy != "observer" || stored.PodUID != "pod-uid-observer" {
		t.Fatalf("stored evidence = %+v ok=%v, want ObservedBy=observer and PodUID", stored, ok)
	}
}

func TestActiveHandlerObservedByIsServerOwned(t *testing.T) {
	now := int64(1500)
	handler, store := newActiveObserverHandler(t, &now)
	reserved := activeReservedLease(t, handler, "pod-spoof", "pod-uid-spoof", "create-spoof")
	revision := store.Revision()
	spoofed := activeCompleteEvidence(reserved.Lease.ID, "pod-uid-spoof", "card-a", "node-a", 1500)
	spoofed.ObservedBy = "some-other-caller"
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-spoof",
		TerminalEvidence: &spoofed,
	}, "observer-token")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "observed_by") {
		t.Fatalf("spoofed observed_by complete = %d %s, want 403 observed_by", rec.Code, rec.Body.String())
	}
	current, ok := store.Manager().Get(reserved.Lease.ID)
	if !ok || current.State != model.LeaseActive || store.Revision() != revision {
		t.Fatalf("spoofed observed_by mutated lease=%+v revision=%d want %d", current, store.Revision(), revision)
	}
	if _, ok := store.TerminalEvidenceFor(reserved.Lease.ID); ok {
		t.Fatal("spoofed observed_by persisted terminal evidence")
	}

	evidence := activeCompleteEvidence(reserved.Lease.ID, "pod-uid-spoof", "card-a", "node-a", 1500)
	evidence.ObservedBy = ""
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-server-owned",
		TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("observer complete with empty observed_by = %d %s", rec.Code, rec.Body.String())
	}
	stored, ok := store.TerminalEvidenceFor(reserved.Lease.ID)
	if !ok || stored.ObservedBy != "observer" {
		t.Fatalf("stored evidence = %+v ok=%v, want server-owned ObservedBy=observer", stored, ok)
	}
}

func TestActiveHandlerEvidenceObserverRestrictedToTerminalRoutes(t *testing.T) {
	now := int64(1500)
	handler, store := newActiveObserverHandler(t, &now)
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-observer-route", PodUID: "pod-uid-observer-route", Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "admit-observer-route",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner admit = %d %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	revision := store.Revision()
	requests := []struct {
		method string
		path   string
		body   any
	}{
		{method: http.MethodPost, path: "/admit", body: AdmitRequest{
			Pod:    protocol.Pod{ID: "pod-observer-admit", PodUID: "pod-uid-observer-admit", Slices: 1, MemoryMiB: 1024},
			CardID: "card-a", Node: "node-a",
		}},
		{method: http.MethodPost, path: "/reserve", body: AdmitRequest{
			Pod:    protocol.Pod{ID: "pod-observer-reserve", Slices: 1, MemoryMiB: 1024},
			CardID: "card-a", Node: "node-a",
		}},
		{method: http.MethodPost, path: "/bind", body: BindRequest{LeaseID: admitted.Lease.ID, PodUID: "pod-uid-late"}},
		{method: http.MethodPost, path: "/activate", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
		{method: http.MethodPost, path: "/heartbeat", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
		{method: http.MethodPost, path: "/unreserve", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
		{method: http.MethodGet, path: "/status", body: nil},
	}
	for _, request := range requests {
		rec := doJSON(t, handler.Mux(), request.method, request.path, request.body, "observer-token")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("observer %s %s = %d %s, want 403", request.method, request.path, rec.Code, rec.Body.String())
		}
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/abort", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "observer-token")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorCodeTerminalEvidenceRequired) {
		t.Fatalf("observer abort without evidence = %d %s, want 409 terminal evidence required", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: admitted.Lease.ID, RequestID: "complete-missing-evidence",
	}, "observer-token")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorCodeTerminalEvidenceRequired) {
		t.Fatalf("observer complete without evidence = %d %s, want 409 terminal evidence required", rec.Code, rec.Body.String())
	}
	incomplete := activeCompleteEvidence(admitted.Lease.ID, "pod-uid-observer-route", "card-a", "node-a", 1500)
	incomplete.DeviceReleased = false
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: admitted.Lease.ID, RequestID: "complete-incomplete-evidence",
		TerminalEvidence: &incomplete,
	}, "observer-token")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorCodeTerminalEvidenceRequired) {
		t.Fatalf("observer complete with incomplete evidence = %d %s, want 409 terminal evidence required", rec.Code, rec.Body.String())
	}
	if current, ok := store.Manager().Get(admitted.Lease.ID); !ok || current.State != model.LeaseActive || store.Revision() != revision {
		t.Fatalf("observer overreach mutated lease=%+v revision=%d want %d", current, store.Revision(), revision)
	}
	evidence := activeCompleteEvidence(admitted.Lease.ID, "pod-uid-observer-route", "card-a", "node-a", 1500)
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: admitted.Lease.ID, RequestID: "complete-observer-valid",
		TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("observer complete with evidence = %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod:    protocol.Pod{ID: "pod-observer-abort", Slices: 1, MemoryMiB: 1024},
		CardID: "card-a", Node: "node-a", RequestID: "reserve-observer-abort",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reserve for abort = %d %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/bind", BindRequest{
		LeaseID: reserved.Lease.ID, PodUID: "pod-uid-observer-abort", RequestID: "bind-observer-abort",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner bind for abort = %d %s", rec.Code, rec.Body.String())
	}
	abortEvidence := activeCompleteEvidence(reserved.Lease.ID, "pod-uid-observer-abort", "card-a", "node-a", 1500)
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/abort", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "abort-observer-evidence",
		TerminalEvidence: &abortEvidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("observer abort with evidence = %d %s", rec.Code, rec.Body.String())
	}
}
