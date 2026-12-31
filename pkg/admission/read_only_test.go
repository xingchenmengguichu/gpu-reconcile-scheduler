package admission

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestReadOnlyCallerRouteBoundary(t *testing.T) {
	handler, _ := newCallerHandler(t, []Caller{
		{Name: "owner", Token: "owner-token"},
		{Name: "reader", Token: "readonly-token", ReadOnly: true},
	})
	mux := handler.Mux()
	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-readonly", PodUID: "pod-uid-readonly", Slices: 1, MemoryMiB: 1024},
		Card: testCard(),
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner admit = %d %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}

	status := doJSON(t, mux, http.MethodGet, "/status", nil, "readonly-token")
	if status.Code != http.StatusOK {
		t.Fatalf("read-only status = %d %s", status.Code, status.Body.String())
	}
	var statusResp StatusResponse
	if err := json.Unmarshal(status.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if statusResp.Live != 1 || len(statusResp.Leases) != 1 || statusResp.Leases[0].ID != admitted.Lease.ID {
		t.Fatalf("read-only status = %+v, want the live lease", statusResp)
	}
	live := doJSON(t, mux, http.MethodGet, "/live-leases", nil, "readonly-token")
	if live.Code != http.StatusOK {
		t.Fatalf("read-only live-leases = %d %s", live.Code, live.Body.String())
	}
	var liveResp LiveLeasesResponse
	if err := json.Unmarshal(live.Body.Bytes(), &liveResp); err != nil {
		t.Fatal(err)
	}
	if len(liveResp.Leases) != 1 || liveResp.Leases[0].PodUID != "pod-uid-readonly" {
		t.Fatalf("read-only live-leases = %+v", liveResp.Leases)
	}
	events := doJSON(t, mux, http.MethodGet, "/events", nil, "readonly-token")
	if events.Code != http.StatusOK || !strings.Contains(events.Body.String(), `"events":[]`) {
		t.Fatalf("read-only events = %d %s, want 200 empty events", events.Code, events.Body.String())
	}
	// This legacy handler has no trusted card source; reaching the handler (503)
	// rather than the read_only wrapper (403) proves the route is allowed.
	cards := doJSON(t, mux, http.MethodGet, "/cards", nil, "readonly-token")
	if cards.Code != http.StatusServiceUnavailable || strings.Contains(cards.Body.String(), "read_only") {
		t.Fatalf("read-only cards = %d %s, want 503 without read_only denial", cards.Code, cards.Body.String())
	}

	revision := handler.store.Revision()
	requests := []struct {
		method string
		path   string
		body   any
	}{
		{method: http.MethodPost, path: "/admit", body: AdmitRequest{
			Pod:  protocol.Pod{ID: "pod-reader-admit", PodUID: "pod-uid-reader-admit", Slices: 1, MemoryMiB: 1024},
			Card: testCard(),
		}},
		{method: http.MethodPost, path: "/reserve", body: AdmitRequest{
			Pod:  protocol.Pod{ID: "pod-reader-reserve", Slices: 1, MemoryMiB: 1024},
			Card: testCard(),
		}},
		{method: http.MethodPost, path: "/reserve-selection", body: SelectionRequest{
			Pod:     protocol.Pod{ID: "pod-reader-select", Slices: 1, MemoryMiB: 1024},
			ClaimID: "ns/claim-reader", AllocationID: "allocation-reader",
			RequestID: "request-reader", Source: "multicard-dra",
		}},
		{method: http.MethodPost, path: "/bind", body: BindRequest{LeaseID: admitted.Lease.ID, PodUID: "pod-uid-other"}},
		{method: http.MethodPost, path: "/activate", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
		{method: http.MethodPost, path: "/heartbeat", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
		{method: http.MethodPost, path: "/complete", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
		{method: http.MethodPost, path: "/abort", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
		{method: http.MethodPost, path: "/unreserve", body: LeaseIDRequest{LeaseID: admitted.Lease.ID}},
	}
	for _, request := range requests {
		rec := doJSON(t, mux, request.method, request.path, request.body, "readonly-token")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "read_only") {
			t.Fatalf("read-only %s %s = %d %s, want 403 read_only", request.method, request.path, rec.Code, rec.Body.String())
		}
	}
	if handler.store.Revision() != revision {
		t.Fatalf("read-only call mutated revision from %d to %d", revision, handler.store.Revision())
	}
	snapshot, err := handler.store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, stored := range snapshot.Leases {
		if stored.ID != admitted.Lease.ID {
			continue
		}
		found = true
		if stored.State != model.LeaseActive {
			t.Fatalf("read-only call changed lease state to %q, want active", stored.State)
		}
	}
	if !found {
		t.Fatalf("read-only call removed lease %q", admitted.Lease.ID)
	}
}

func TestActiveHandlerReadOnlyCallerBoundary(t *testing.T) {
	now := int64(1500)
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
			{Name: "extender", Token: "readonly-token", ReadOnly: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	reserved := activeReservedLease(t, handler, "pod-readonly-active", "pod-uid-readonly-active", "create-readonly-active")

	rec := doJSON(t, handler.Mux(), http.MethodGet, "/live-leases", nil, "readonly-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only live-leases = %d %s", rec.Code, rec.Body.String())
	}
	var live LiveLeasesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &live); err != nil {
		t.Fatal(err)
	}
	if len(live.Leases) != 1 || live.Leases[0].ID != reserved.Lease.ID ||
		live.Leases[0].PodUID != "pod-uid-readonly-active" {
		t.Fatalf("read-only live-leases = %+v", live.Leases)
	}
	rec = doJSON(t, handler.Mux(), http.MethodGet, "/status", nil, "readonly-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only status = %d %s", rec.Code, rec.Body.String())
	}

	evidence := activeCompleteEvidence(reserved.Lease.ID, "pod-uid-readonly-active", "card-a", "node-a", 1500)
	revision := store.Revision()
	requests := []struct {
		path string
		body any
	}{
		{path: "/reserve", body: AdmitRequest{
			Pod:    protocol.Pod{ID: "pod-readonly-reserve", Slices: 1, MemoryMiB: 1024},
			CardID: "card-a", Node: "node-a",
		}},
		{path: "/reserve-selection", body: SelectionRequest{
			Pod:     protocol.Pod{ID: "pod-readonly-select", Slices: 1, MemoryMiB: 1024},
			ClaimID: "ns/claim-readonly-select", AllocationID: "allocation-readonly-select",
			RequestID: "request-readonly-select", Source: "multicard-dra",
		}},
		{path: "/bind", body: BindRequest{LeaseID: reserved.Lease.ID, PodUID: "pod-uid-other"}},
		{path: "/activate", body: LeaseIDRequest{LeaseID: reserved.Lease.ID}},
		{path: "/heartbeat", body: LeaseIDRequest{LeaseID: reserved.Lease.ID}},
		{path: "/complete", body: LeaseIDRequest{LeaseID: reserved.Lease.ID, TerminalEvidence: &evidence}},
		{path: "/abort", body: LeaseIDRequest{LeaseID: reserved.Lease.ID, TerminalEvidence: &evidence}},
		{path: "/unreserve", body: LeaseIDRequest{LeaseID: reserved.Lease.ID}},
	}
	for _, request := range requests {
		rec := doJSON(t, handler.Mux(), http.MethodPost, request.path, request.body, "readonly-token")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "read_only") {
			t.Fatalf("read-only %s = %d %s, want 403 read_only", request.path, rec.Code, rec.Body.String())
		}
	}
	if store.Revision() != revision {
		t.Fatalf("read-only active call mutated revision from %d to %d", revision, store.Revision())
	}
	if current, ok := store.Manager().Get(reserved.Lease.ID); !ok || current.State != model.LeaseActive {
		t.Fatalf("read-only active call changed lease = %+v ok=%v", current, ok)
	}

	// The evidence observer remains restricted to terminal routes.
	for _, path := range []string{"/status", "/live-leases", "/cards", "/catalog", "/events"} {
		rec := doJSON(t, handler.Mux(), http.MethodGet, path, nil, "observer-token")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("observer GET %s = %d %s, want 403", path, rec.Code, rec.Body.String())
		}
	}
}

func TestValidateActiveCallersReadOnlyDoesNotCountAsCreator(t *testing.T) {
	if err := ValidateCallers([]Caller{{Name: "reader", Token: "token-r", ReadOnly: true}}); err != nil {
		t.Fatalf("ValidateCallers(read_only) = %v", err)
	}
	cases := []struct {
		name    string
		callers []Caller
		want    string
	}{
		{
			name:    "read-only only",
			callers: []Caller{{Name: "reader", Token: "token-r", ReadOnly: true}},
			want:    "creator",
		},
		{
			name: "read-only and observer lacks creator",
			callers: []Caller{
				{Name: "reader", Token: "token-r", ReadOnly: true},
				{Name: "observer", Token: "token-o", EvidenceObserver: true},
			},
			want: "creator",
		},
		{
			name: "read-only and creator lacks observer",
			callers: []Caller{
				{Name: "reader", Token: "token-r", ReadOnly: true},
				{Name: "owner", Token: "token-c"},
			},
			want: "evidence_observer",
		},
		{
			name: "read-only combined with evidence observer",
			callers: []Caller{
				{Name: "owner", Token: "token-c"},
				{Name: "reader", Token: "token-o", ReadOnly: true, EvidenceObserver: true},
			},
			want: "cannot combine read_only and evidence_observer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateActiveCallers(tc.callers); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateActiveCallers error = %v, want substring %q", err, tc.want)
			}
		})
	}
	valid := []Caller{
		{Name: "owner", Token: "token-c"},
		{Name: "observer", Token: "token-o", EvidenceObserver: true},
		{Name: "reader", Token: "token-r", ReadOnly: true},
	}
	if err := ValidateActiveCallers(valid); err != nil {
		t.Fatalf("ValidateActiveCallers(valid active readers) = %v", err)
	}
}

func TestLoadCallersFileReadOnly(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "callers.json")
	body := `{"callers":[{"name":"owner","token":"owner-token"},{"name":"observer","token":"observer-token","evidence_observer":true},{"name":"extender","token":"readonly-token","read_only":true}]}`
	if err := os.WriteFile(valid, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	callers, err := LoadCallersFile(valid)
	if err != nil {
		t.Fatalf("LoadCallersFile: %v", err)
	}
	if len(callers) != 3 || !callers[2].ReadOnly || callers[2].EvidenceObserver {
		t.Fatalf("loaded callers = %+v, want read_only third caller", callers)
	}
	if err := ValidateActiveCallers(callers); err != nil {
		t.Fatalf("ValidateActiveCallers(loaded) = %v", err)
	}

	conflict := filepath.Join(dir, "conflict.json")
	if err := os.WriteFile(conflict, []byte(`{"callers":[{"name":"both","token":"token","read_only":true,"evidence_observer":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCallersFile(conflict); err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Fatalf("LoadCallersFile conflicting roles error = %v", err)
	}
}
