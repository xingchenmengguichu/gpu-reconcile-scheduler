package admission

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newReadOnlyViewHandler(t *testing.T, cards []model.Card, audit *AuditLog, mutate func(*Config)) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		Cards: &mutableCardSource{cards: cards},
		Audit: audit,
		Callers: []Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "reader", Token: "readonly-token", ReadOnly: true},
			{Name: "tenant-reader", Token: "tenant-token", Tenants: []string{"team-a"}, ReadOnly: true},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		Now: func() int64 { return 1500 },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	handler, err := NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return handler, store
}

func TestCardsEndpointReturnsTrustedSnapshotAndLiveLeaseCounts(t *testing.T) {
	cardA := model.Card{
		ID: "card-a", Node: "node-a", UUID: "GPU-a", PCIAddress: "0000:01:00.0",
		Form: model.FormTimeSlice, SliceCount: 4, UsedSlices: 1,
		MemoryMiB: 8192, DeclaredFreeMiB: 8192,
		MeasuredFreeMiB: 7168, MeasuredUsedMiB: 1024, MeasuredAtMillis: 1000,
		DeclaredSource: model.DeclaredSourceAllocator, AllocatorID: "allocator-a",
		AllocatorEpoch: 1, AllocatorSequence: 1, DeclaredSampledAtMillis: 1000,
	}
	cardB := model.Card{
		ID: "card-b", Node: "node-b", Form: model.FormWhole, SliceCount: 1,
		MemoryMiB: 4096, DeclaredFreeMiB: 4096,
		MeasuredFreeMiB: 4096, MeasuredUsedMiB: 0, MeasuredAtMillis: 1000,
		DeclaredSource: model.DeclaredSourceStaticCapacity, Stale: true,
	}
	handler, store := newReadOnlyViewHandler(t, []model.Card{cardB, cardA}, nil, nil)
	mux := handler.Mux()
	if rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod:       protocolPod("ns/pod-card-a"),
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-card-a",
	}, "owner-token"); rec.Code != http.StatusOK {
		t.Fatalf("reserve card-a = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.Reserve(
		model.Pod{ID: "ns/pod-card-b", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-b", CardID: "card-b"}, cardB, 1000,
	); err != nil {
		t.Fatalf("direct reserve card-b: %v", err)
	}

	rec := doJSON(t, mux, http.MethodGet, "/cards", nil, "readonly-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /cards = %d %s", rec.Code, rec.Body.String())
	}
	var response CardsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Cards) != 2 {
		t.Fatalf("cards = %+v, want two", response.Cards)
	}
	if response.Cards[0].ID != "card-a" || response.Cards[1].ID != "card-b" {
		t.Fatalf("card order = %q, %q; want card-a then card-b", response.Cards[0].ID, response.Cards[1].ID)
	}
	got := response.Cards[0]
	if got.Node != "node-a" || got.UUID != "GPU-a" || got.PCIAddress != "0000:01:00.0" ||
		got.Form != string(model.FormTimeSlice) || got.SliceCount != 4 || got.UsedSlices != 1 ||
		got.MemoryMiB != 8192 || got.DeclaredFreeMiB != 8192 || got.MeasuredFreeMiB != 7168 ||
		got.MeasuredUsedMiB != 1024 || got.MeasuredAtMillis != 1000 || got.Stale ||
		got.DeclaredSource != model.DeclaredSourceAllocator || got.DeclaredSampledAtMillis != 1000 ||
		got.LiveLeases != 1 {
		t.Fatalf("card-a view = %+v", got)
	}
	if response.Cards[1].LiveLeases != 1 || !response.Cards[1].Stale ||
		response.Cards[1].DeclaredSource != model.DeclaredSourceStaticCapacity {
		t.Fatalf("card-b view = %+v", response.Cards[1])
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"tenant", "claim_id", "pod_id", "allocation_id", "caller"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("GET /cards leaked %q: %s", forbidden, body)
		}
	}

	if rec := doJSON(t, mux, http.MethodGet, "/cards", nil, "owner-token"); rec.Code != http.StatusOK {
		t.Fatalf("owner GET /cards = %d %s", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		name   string
		token  string
		method string
		path   string
		body   any
		want   int
		allow  string
	}{
		{name: "tenant scoped", token: "tenant-token", method: http.MethodGet, path: "/cards", want: http.StatusForbidden},
		{name: "observer", token: "observer-token", method: http.MethodGet, path: "/cards", want: http.StatusForbidden},
		{name: "unauthenticated", token: "", method: http.MethodGet, path: "/cards", want: http.StatusUnauthorized},
		{name: "wrong method", token: "readonly-token", method: http.MethodPost, path: "/cards", want: http.StatusMethodNotAllowed, allow: http.MethodGet},
		{name: "query rejected", token: "readonly-token", method: http.MethodGet, path: "/cards?node=node-a", want: http.StatusBadRequest},
	} {
		rec := doJSON(t, mux, tc.method, tc.path, tc.body, tc.token)
		if rec.Code != tc.want {
			t.Fatalf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
		if tc.allow != "" && rec.Header().Get("Allow") != tc.allow {
			t.Fatalf("%s Allow = %q, want %q", tc.name, rec.Header().Get("Allow"), tc.allow)
		}
	}
	withBody := httptest.NewRequest(http.MethodGet, "/cards", strings.NewReader(`{}`))
	withBody.Header.Set("Authorization", "Bearer readonly-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, withBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /cards with body = %d %s, want 400", rec.Code, rec.Body.String())
	}

	t.Run("missing card source", func(t *testing.T) {
		handler, _ := newReadOnlyViewHandler(t, nil, nil, func(cfg *Config) {
			cfg.Cards = nil
			cfg.AllowRequestCards = true
		})
		rec := doJSON(t, handler.Mux(), http.MethodGet, "/cards", nil, "readonly-token")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /cards without source = %d %s, want 503", rec.Code, rec.Body.String())
		}
	})
	t.Run("card source error", func(t *testing.T) {
		handler, _ := newReadOnlyViewHandler(t, nil, nil, func(cfg *Config) {
			cfg.Cards = &mutableCardSource{err: errors.New("snapshot unreadable")}
		})
		rec := doJSON(t, handler.Mux(), http.MethodGet, "/cards", nil, "readonly-token")
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "snapshot unreadable") {
			t.Fatalf("GET /cards source error = %d %s, want 503", rec.Code, rec.Body.String())
		}
	})
}

func TestEventsEndpointTailPermissionsAndLimits(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	auditLog, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = auditLog.Close() }()
	handler, _ := newReadOnlyViewHandler(t, []model.Card{selectionCard("card-a", 8192)}, auditLog, nil)
	mux := handler.Mux()
	for _, podID := range []string{"ns/pod-e1", "ns/pod-e2", "ns/pod-e3", "ns/pod-e4"} {
		request := AdmitRequest{
			Pod:       protocolPod(podID),
			CardID:    "card-a",
			Node:      "node-a",
			RequestID: "request-" + podID,
		}
		if rec := doJSON(t, mux, http.MethodPost, "/reserve", request, "owner-token"); rec.Code != http.StatusOK {
			t.Fatalf("reserve %s = %d %s", podID, rec.Code, rec.Body.String())
		}
	}

	rec := doJSON(t, mux, http.MethodGet, "/events?limit=2", nil, "readonly-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /events?limit=2 = %d %s", rec.Code, rec.Body.String())
	}
	var response EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Events) != 2 || response.Events[0].Sequence != 3 || response.Events[1].Sequence != 4 ||
		response.Events[1].PodID != "ns/pod-e4" || response.Events[1].Kind != "reserve" {
		t.Fatalf("events tail = %+v, want sequences 3 and 4", response.Events)
	}
	defaultRec := doJSON(t, mux, http.MethodGet, "/events", nil, "readonly-token")
	if defaultRec.Code != http.StatusOK {
		t.Fatalf("GET /events = %d %s", defaultRec.Code, defaultRec.Body.String())
	}
	var all EventsResponse
	if err := json.Unmarshal(defaultRec.Body.Bytes(), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Events) != 4 || all.Events[0].Sequence != 1 || all.Events[3].Sequence != 4 {
		t.Fatalf("default events = %+v, want four ascending", all.Events)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/events?limit=200", nil, "readonly-token"); rec.Code != http.StatusOK {
		t.Fatalf("GET /events?limit=200 = %d %s, want 200", rec.Code, rec.Body.String())
	}

	for _, path := range []string{
		"/events?limit=",
		"/events?limit=0",
		"/events?limit=-1",
		"/events?limit=abc",
		"/events?limit=201",
		"/events?limit=1&limit=2",
		"/events?unknown=1",
		"/events?limit=1&extra=1",
	} {
		rec := doJSON(t, mux, http.MethodGet, path, nil, "readonly-token")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", path, rec.Code, rec.Body.String())
		}
	}
	malformed := httptest.NewRequest(http.MethodGet, "/events", nil)
	malformed.Header.Set("Authorization", "Bearer readonly-token")
	malformed.URL.RawQuery = "limit=%zz"
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, malformed)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed events query = %d %s, want 400", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		name   string
		token  string
		method string
		path   string
		want   int
		allow  string
	}{
		{name: "tenant scoped", token: "tenant-token", method: http.MethodGet, path: "/events", want: http.StatusForbidden},
		{name: "observer", token: "observer-token", method: http.MethodGet, path: "/events", want: http.StatusForbidden},
		{name: "unauthenticated", token: "", method: http.MethodGet, path: "/events", want: http.StatusUnauthorized},
		{name: "wrong method", token: "readonly-token", method: http.MethodPost, path: "/events", want: http.StatusMethodNotAllowed, allow: http.MethodGet},
	} {
		rec := doJSON(t, mux, tc.method, tc.path, nil, tc.token)
		if rec.Code != tc.want {
			t.Fatalf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
		if tc.allow != "" && rec.Header().Get("Allow") != tc.allow {
			t.Fatalf("%s Allow = %q, want %q", tc.name, rec.Header().Get("Allow"), tc.allow)
		}
	}
	withBody := httptest.NewRequest(http.MethodGet, "/events?limit=1", strings.NewReader(`{}`))
	withBody.Header.Set("Authorization", "Bearer readonly-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, withBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /events with body = %d %s, want 400", rec.Code, rec.Body.String())
	}

	t.Run("audit disabled", func(t *testing.T) {
		disabled, _ := newReadOnlyViewHandler(t, []model.Card{selectionCard("card-a", 8192)}, nil, nil)
		rec := doJSON(t, disabled.Mux(), http.MethodGet, "/events", nil, "readonly-token")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"events":[]`) {
			t.Fatalf("GET /events without audit = %d %s, want 200 empty events", rec.Code, rec.Body.String())
		}
	})
}

func TestAuditLogTailAcrossRotatedCompressedBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	log, err := OpenAuditLogWithOptions(path, AuditLogOptions{MaxBytes: 1, Backups: 2, Compress: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	for index := 1; index <= 5; index++ {
		if err := log.Append(AuditEvent{AtMillis: int64(1000 + index), Kind: "admit", PodID: "ns/pod"}); err != nil {
			t.Fatalf("append %d: %v", index, err)
		}
	}
	events, err := log.Tail(3)
	if err != nil {
		t.Fatalf("Tail: %v", err)
	}
	if len(events) != 3 || events[0].Sequence != 3 || events[1].Sequence != 4 || events[2].Sequence != 5 {
		t.Fatalf("tail = %+v, want sequences 3,4,5", events)
	}
	if _, err := os.Stat(path + ".1.gz"); err != nil {
		t.Fatalf("rotated backup is not compressed: %v", err)
	}
	one, err := log.Tail(1)
	if err != nil || len(one) != 1 || one[0].Sequence != 5 {
		t.Fatalf("Tail(1) = %+v err=%v, want sequence 5", one, err)
	}
	many, err := log.Tail(10)
	if err != nil || len(many) != 3 || many[2].Sequence != 5 {
		t.Fatalf("Tail(10) = %+v err=%v, want retained sequences", many, err)
	}
	var disabled *AuditLog
	empty, err := disabled.Tail(5)
	if err != nil || len(empty) != 0 {
		t.Fatalf("nil audit Tail = %+v err=%v, want empty", empty, err)
	}
}
