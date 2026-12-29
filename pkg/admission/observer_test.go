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

func TestActiveHandlerRequiresEvidenceObserverForTerminalEvidence(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{activationCard()}}
	handler, err := NewActiveHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: source,
		Callers: []Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		Now: func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-observer", Slices: 1, MemoryMiB: 1024},
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "create-observer",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reserve = %d %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-observer",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner activate = %d %s", rec.Code, rec.Body.String())
	}
	evidence := lease.TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: 1500}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-owner",
		TerminalEvidence: &evidence,
	}, "owner-token")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "evidence observer") {
		t.Fatalf("owner self-attested complete = %d %s, want 403 observer requirement", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-observer",
		TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("observer complete = %d %s", rec.Code, rec.Body.String())
	}
	stored, ok := store.TerminalEvidenceFor(reserved.Lease.ID)
	if !ok || stored.ObservedBy != "observer" {
		t.Fatalf("stored evidence = %+v ok=%v, want ObservedBy=observer", stored, ok)
	}
}
