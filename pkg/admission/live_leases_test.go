package admission

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func liveTestCard(node, cardID string) protocol.Card {
	return protocol.Card{
		ID: cardID, Node: node, SliceCount: 4, MemoryMiB: 4096,
		DeclaredFreeMiB: 4096, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
}

func TestLiveLeasesRouteMinimizedFilteredAndSorted(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	mux := handler.Mux()
	cardA := liveTestCard("node-a", "card-a")
	cardB := liveTestCard("node-b", "card-b")

	active := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-active", Slices: 1, MemoryMiB: 1024, Tenant: "team-a"},
		Card:      cardA,
		RequestID: "req-active",
	}, "")
	if active.Code != http.StatusOK {
		t.Fatalf("admit active code = %d, body = %s", active.Code, active.Body.String())
	}
	var activeResp LeaseResponse
	if err := json.Unmarshal(active.Body.Bytes(), &activeResp); err != nil {
		t.Fatal(err)
	}
	pending := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocol.Pod{ID: "pod-pending", Slices: 2, MemoryMiB: 2048, Tenant: "team-b"},
		Card:      cardB,
		RequestID: "req-pending",
	}, "")
	if pending.Code != http.StatusOK {
		t.Fatalf("reserve pending code = %d, body = %s", pending.Code, pending.Body.String())
	}
	var pendingResp LeaseResponse
	if err := json.Unmarshal(pending.Body.Bytes(), &pendingResp); err != nil {
		t.Fatal(err)
	}
	terminal := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-terminal", Slices: 1, MemoryMiB: 1024, Tenant: "team-c"},
		Card: cardA,
	}, "")
	if terminal.Code != http.StatusOK {
		t.Fatalf("admit terminal code = %d, body = %s", terminal.Code, terminal.Body.String())
	}
	var terminalResp LeaseResponse
	if err := json.Unmarshal(terminal.Body.Bytes(), &terminalResp); err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: terminalResp.Lease.ID}, ""); rec.Code != http.StatusOK {
		t.Fatalf("complete terminal code = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec := doJSON(t, mux, http.MethodGet, "/live-leases", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("live-leases code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 1 {
		t.Fatalf("response keys = %v, want only leases", raw)
	}
	entries, ok := raw["leases"].([]any)
	if !ok || len(entries) != 2 {
		t.Fatalf("leases = %#v, want 2 live entries", raw["leases"])
	}
	expectedKeys := map[string]bool{
		"id": true, "pod_id": true, "node": true, "card_id": true, "state": true,
		"start_millis": true, "activation_millis": true, "slices": true, "memory_mib": true,
	}
	for index, entry := range entries {
		fields, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("lease %d = %#v, want object", index, entry)
		}
		if len(fields) != len(expectedKeys) {
			t.Fatalf("lease %d fields = %v, want exactly %v", index, fields, expectedKeys)
		}
		for key := range expectedKeys {
			if _, ok := fields[key]; !ok {
				t.Fatalf("lease %d missing %q: %v", index, key, fields)
			}
		}
		for _, forbidden := range []string{
			"tenant", "caller", "request_id", "end_millis",
			"last_active_millis", "sensitive", "released", "failed",
		} {
			if strings.Contains(rec.Body.String(), forbidden) {
				t.Fatalf("response leaked forbidden field/text %q: %s", forbidden, rec.Body.String())
			}
		}
	}
	var resp LiveLeasesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Leases) != 2 || resp.Leases[0].ID != activeResp.Lease.ID || resp.Leases[1].ID != pendingResp.Lease.ID {
		t.Fatalf("sorted live leases = %+v, want ids %s, %s", resp.Leases, activeResp.Lease.ID, pendingResp.Lease.ID)
	}
	if resp.Leases[0].Node != "node-a" || resp.Leases[0].CardID != "card-a" ||
		resp.Leases[0].PodID != "pod-active" || resp.Leases[0].PodUID != "" ||
		resp.Leases[0].State != "active" || resp.Leases[0].StartMillis != 1500 ||
		resp.Leases[0].ActivationMillis != 1500 || resp.Leases[0].Slices != 1 || resp.Leases[0].MemoryMiB != 1024 {
		t.Fatalf("active summary = %+v", resp.Leases[0])
	}
	if resp.Leases[1].Node != "node-b" || resp.Leases[1].CardID != "card-b" ||
		resp.Leases[1].PodID != "pod-pending" ||
		resp.Leases[1].State != "pending" || resp.Leases[1].ActivationMillis != 0 ||
		resp.Leases[1].Slices != 2 || resp.Leases[1].MemoryMiB != 2048 {
		t.Fatalf("pending summary = %+v", resp.Leases[1])
	}

	for _, tc := range []struct {
		query string
		want  string
	}{
		{"?node=node-a", activeResp.Lease.ID},
		{"?node=node-b", pendingResp.Lease.ID},
		{"?node=node%2Da", activeResp.Lease.ID},
	} {
		filtered := doJSON(t, mux, http.MethodGet, "/live-leases"+tc.query, nil, "")
		if filtered.Code != http.StatusOK {
			t.Fatalf("filtered %s code = %d, body = %s", tc.query, filtered.Code, filtered.Body.String())
		}
		var got LiveLeasesResponse
		if err := json.Unmarshal(filtered.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Leases) != 1 || got.Leases[0].ID != tc.want {
			t.Fatalf("filtered %s leases = %+v, want %s", tc.query, got.Leases, tc.want)
		}
	}
	empty := doJSON(t, mux, http.MethodGet, "/live-leases?node=node-missing", nil, "")
	if empty.Code != http.StatusOK || strings.TrimSpace(empty.Body.String()) != `{"leases":[]}` {
		t.Fatalf("empty filter = %d %s, want 200 {\\\"leases\\\":[]}", empty.Code, empty.Body.String())
	}
}

func TestLiveLeasesIncludesBoundPodUID(t *testing.T) {
	now := int64(1500)
	handler, _ := newActiveObserverHandler(t, &now)
	reserved := activeReservedLease(t, handler, "pod-live-uid", "pod-uid-live", "create-live-uid")
	rec := doJSON(t, handler.Mux(), http.MethodGet, "/live-leases", nil, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("live-leases code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp LiveLeasesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Leases) != 1 || resp.Leases[0].ID != reserved.Lease.ID ||
		resp.Leases[0].PodID != "pod-live-uid" ||
		resp.Leases[0].PodUID != "pod-uid-live" ||
		resp.Leases[0].PodBoundMillis != now {
		t.Fatalf("live leases = %+v, want bound pod identity and bind timestamp", resp.Leases)
	}
	for _, forbidden := range []string{"tenant", "caller", "request_id", "end_millis"} {
		if strings.Contains(rec.Body.String(), forbidden) {
			t.Fatalf("response leaked forbidden field %q: %s", forbidden, rec.Body.String())
		}
	}
}

func TestLiveLeasesAuthorizationScopesFullVisibility(t *testing.T) {
	handler, _ := newCallerHandler(t, []Caller{
		{Name: "scheduler-a", Token: "token-a", Tenants: []string{"team-a"}},
		{Name: "scheduler-b", Token: "token-b", Tenants: []string{"team-b"}},
		{Name: "observer", Token: "token-o"},
	})
	mux := handler.Mux()
	for _, tc := range []struct {
		token, pod, tenant, card string
	}{
		{"token-a", "pod-a", "team-a", "card-a"},
		{"token-b", "pod-b", "team-b", "card-b"},
	} {
		rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
			Pod:  protocol.Pod{ID: tc.pod, Slices: 1, MemoryMiB: 1024, Tenant: tc.tenant},
			Card: liveTestCard("node-a", tc.card),
		}, tc.token)
		if rec.Code != http.StatusOK {
			t.Fatalf("reserve %s code = %d, body = %s", tc.token, rec.Code, rec.Body.String())
		}
	}

	for _, tc := range []struct {
		token string
		path  string
	}{
		{"token-a", "/live-leases"},
		{"token-a", "/live-leases?node=node-a"},
		{"token-b", "/live-leases"},
	} {
		rec := doJSON(t, mux, http.MethodGet, tc.path, nil, tc.token)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("tenant-scoped %s %s code = %d, body = %s", tc.token, tc.path, rec.Code, rec.Body.String())
		}
	}
	if rec := doJSON(t, mux, http.MethodGet, "/live-leases", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token live-leases code = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/live-leases", nil, "bad-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token live-leases code = %d, want 401", rec.Code)
	}

	observer := doJSON(t, mux, http.MethodGet, "/live-leases", nil, "token-o")
	if observer.Code != http.StatusOK {
		t.Fatalf("observer live-leases code = %d, body = %s", observer.Code, observer.Body.String())
	}
	var full LiveLeasesResponse
	if err := json.Unmarshal(observer.Body.Bytes(), &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Leases) != 2 {
		t.Fatalf("observer live leases = %+v, want both live leases", full.Leases)
	}

	admin, err := NewHandler(Config{
		Store:             handler.store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             "shared",
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, admin.Mux(), http.MethodGet, "/live-leases", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin missing token code = %d, want 401", rec.Code)
	}
	shared := doJSON(t, admin.Mux(), http.MethodGet, "/live-leases", nil, "shared")
	if shared.Code != http.StatusOK {
		t.Fatalf("shared token live-leases code = %d, body = %s", shared.Code, shared.Body.String())
	}
	var sharedView LiveLeasesResponse
	if err := json.Unmarshal(shared.Body.Bytes(), &sharedView); err != nil {
		t.Fatal(err)
	}
	if len(sharedView.Leases) != 2 {
		t.Fatalf("shared token live leases = %+v, want both", sharedView.Leases)
	}

	open, _ := newTestHandler(t, "")
	if rec := doJSON(t, open.Mux(), http.MethodGet, "/live-leases", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("legacy open live-leases code = %d, body = %s", rec.Code, rec.Body.String())
	}
}

type countingLiveLeaseStore struct {
	*lease.Store
	snapshotCalls int
	liveCalls     int
}

func (s *countingLiveLeaseStore) Snapshot() (lease.Snapshot, error) {
	s.snapshotCalls++
	return s.Store.Snapshot()
}

func (s *countingLiveLeaseStore) LiveLeases() ([]model.Lease, error) {
	s.liveCalls++
	return s.Store.LiveLeases()
}

func TestLiveLeasesRouteUsesLiveOnlyStorePath(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &countingLiveLeaseStore{Store: store}
	handler, err := NewHandler(Config{
		Store:             wrapped,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(
		model.Pod{ID: "pod-live-path", PodUID: "pod-uid-live-path", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, model.Card{
			ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		}, 1000,
	); err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, handler.Mux(), http.MethodGet, "/live-leases", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("live-leases code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if wrapped.liveCalls != 1 || wrapped.snapshotCalls != 0 {
		t.Fatalf("store calls live=%d snapshot=%d, want live=1 snapshot=0", wrapped.liveCalls, wrapped.snapshotCalls)
	}
	var resp LiveLeasesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Leases) != 1 || resp.Leases[0].PodID != "pod-live-path" ||
		resp.Leases[0].PodUID != "pod-uid-live-path" || resp.Leases[0].PodBoundMillis != 1000 {
		t.Fatalf("live leases = %+v, want populated pod identity", resp.Leases)
	}
}

func TestLiveLeasesStrictQueryAndMethodValidation(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	mux := handler.Mux()
	for _, path := range []string{
		"/live-leases?node=",
		"/live-leases?node",
		"/live-leases?node=node-a&node=node-b",
		"/live-leases?unknown=1",
		"/live-leases?node=node-a&extra=1",
		"/live-leases?node=" + strings.Repeat("n", maxIdentifierBytes+1),
		"/live-leases?node=a;b",
	} {
		rec := doJSON(t, mux, http.MethodGet, path, nil, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s code = %d, body = %s, want 400", path, rec.Code, rec.Body.String())
		}
	}

	malformed := httptest.NewRequest(http.MethodGet, "/live-leases", nil)
	malformed.URL.RawQuery = "node=%zz"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, malformed)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed query code = %d, body = %s, want 400", rec.Code, rec.Body.String())
	}

	post := doJSON(t, mux, http.MethodPost, "/live-leases", nil, "")
	if post.Code != http.StatusMethodNotAllowed || post.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("POST live-leases = %d Allow=%q, want 405 GET", post.Code, post.Header().Get("Allow"))
	}
	withBody := httptest.NewRequest(http.MethodGet, "/live-leases", bytes.NewBufferString(`{}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, withBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET live-leases with body code = %d, body = %s, want 400", rec.Code, rec.Body.String())
	}
}
