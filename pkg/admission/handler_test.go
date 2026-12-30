package admission

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newTestHandler(t *testing.T, token string) (*Handler, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Token:             token,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, path
}

func testCard() protocol.Card {
	return protocol.Card{
		ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048,
		DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 0,
		MeasuredAtMillis: 1000,
	}
}

func doJSON(t *testing.T, handler http.Handler, method, path string, body any, token string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestBindRejectsMissingIdentityBeforeStoreMutation(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	mux := handler.Mux()
	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-bind-identity", Slices: 1, MemoryMiB: 1024}, Card: testCard(),
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	before, err := handler.store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, mux, http.MethodPost, "/bind", BindRequest{
		LeaseID: reserved.Lease.ID, RequestID: "bind-missing-identity",
	}, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bind without identity code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "claim_id") || !strings.Contains(rec.Body.String(), "claim_uid") || !strings.Contains(rec.Body.String(), "pod_uid") {
		t.Fatalf("bind without identity body = %s", rec.Body.String())
	}
	after, err := handler.store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != before.Revision || !reflect.DeepEqual(after.Leases, before.Leases) {
		t.Fatalf("rejected bind mutated store: revision %d -> %d", before.Revision, after.Revision)
	}
}

func TestAdmissionLifecycleAndStatus(t *testing.T) {
	handler, path := newTestHandler(t, "")
	mux := handler.Mux()
	card := testCard()
	pod := protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024, Tenant: "tenant-a"}

	rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: pod, Card: card}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var admitted LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted.Lease.ID != "lease-1" || admitted.Lease.State != string(model.LeaseActive) ||
		admitted.Lease.CardID != "card-a" || admitted.Lease.Node != "node-a" {
		t.Fatalf("admitted lease = %+v", admitted.Lease)
	}

	rec = doJSON(t, mux, http.MethodGet, "/status", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var status StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Epoch != 0 || status.Revision != 1 || status.Live != 1 || status.Terminal != 0 || len(status.Leases) != 1 {
		t.Fatalf("status = %+v", status)
	}

	rec = doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var completed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Lease.State != string(model.LeaseReleased) || completed.Lease.EndMillis != 1500 {
		t.Fatalf("completed lease = %+v", completed.Lease)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate complete code = %d, want 409", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/abort", LeaseIDRequest{LeaseID: "lease-missing"}, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown abort code = %d, want 404", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/abort", LeaseIDRequest{LeaseID: admitted.Lease.ID}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("terminal abort code = %d, want 409", rec.Code)
	}

	tooLarge := protocol.Pod{ID: "pod-2", Slices: 3, MemoryMiB: 1024}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: tooLarge, Card: card}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("oversized admit code = %d, want 409", rec.Code)
	}

	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Manager().Get(admitted.Lease.ID)
	if !ok || got.State != model.LeaseReleased || got.EndMillis != 1500 {
		t.Fatalf("reopened lease = %+v, want released at 1500", got)
	}
}

func TestAdmissionReserveLifecycleAndHeartbeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1500)
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now:               func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	card := testCard()
	rec := doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-pending", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	if reserved.Lease.State != string(model.LeasePending) {
		t.Fatalf("reserved lease = %+v, want pending", reserved.Lease)
	}
	now = 1600
	if rec := doJSON(t, mux, http.MethodPost, "/heartbeat", LeaseIDRequest{LeaseID: reserved.Lease.ID}, ""); rec.Code != http.StatusOK {
		t.Fatalf("pending heartbeat code = %d, body = %s", rec.Code, rec.Body.String())
	}
	now = 1700
	if rec := doJSON(t, mux, http.MethodPost, "/activate", LeaseIDRequest{LeaseID: reserved.Lease.ID}, ""); rec.Code != http.StatusOK {
		t.Fatalf("activate code = %d, body = %s", rec.Code, rec.Body.String())
	}
	now = 1800
	if rec := doJSON(t, mux, http.MethodPost, "/heartbeat", LeaseIDRequest{LeaseID: reserved.Lease.ID}, ""); rec.Code != http.StatusOK {
		t.Fatalf("active heartbeat code = %d, body = %s", rec.Code, rec.Body.String())
	}
	now = 1700
	if rec := doJSON(t, mux, http.MethodPost, "/heartbeat", LeaseIDRequest{LeaseID: reserved.Lease.ID}, ""); rec.Code != http.StatusConflict {
		t.Fatalf("backwards heartbeat code = %d, want 409", rec.Code)
	}

	now = 1900
	rec = doJSON(t, mux, http.MethodPost, "/reserve", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-unreserve", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("second reserve code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var second LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/unreserve", LeaseIDRequest{LeaseID: second.Lease.ID}, ""); rec.Code != http.StatusOK {
		t.Fatalf("unreserve code = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, mux, http.MethodGet, "/status", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d", rec.Code)
	}
	var status StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Live != 1 || status.Terminal != 1 {
		t.Fatalf("status = %+v, want one live and one terminal lease", status)
	}
	reopened, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Manager().Get(reserved.Lease.ID)
	if !ok || got.State != model.LeaseActive || got.LastActiveMillis != 1800 {
		t.Fatalf("reopened active lease = %+v", got)
	}
}

func TestAdmissionReadyAndFencedStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		AllowRequestCards: true,
		Now:               func() int64 { return 1500 },
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := handler.Mux()
	if rec := doJSON(t, mux, http.MethodGet, "/readyz", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("readyz code = %d, want 200", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, want 200", rec.Code)
	}
	next, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Takeover(); err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("fenced status code = %d, want 503", rec.Code)
	}

	notReady, err := NewHandler(Config{
		Store:             store,
		AllowRequestCards: true,
		Ready:             func() error { return errors.New("store unavailable") },
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := doJSON(t, notReady.Mux(), http.MethodGet, "/readyz", nil, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unready code = %d, want 503", rec.Code)
	}
	if rec := doJSON(t, notReady.Mux(), http.MethodGet, "/healthz", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz code = %d, want 200", rec.Code)
	}
}

func TestAdmissionAuthMethodsAndValidation(t *testing.T) {
	handler, _ := newTestHandler(t, "secret")
	mux := handler.Mux()
	card := testCard()
	pod := protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}
	body := AdmitRequest{Pod: pod, Card: card}

	if rec := doJSON(t, mux, http.MethodPost, "/admit", body, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token code = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", body, "wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token code = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", body, "secret"); rec.Code != http.StatusOK {
		t.Fatalf("valid token code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodGet, "/healthz", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz code = %d, want 200", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/status", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status code = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodGet, "/admit", nil, "secret"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /admit code = %d, want 405", rec.Code)
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", map[string]any{"pod": pod, "card": card, "unknown": true}, "secret"); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field code = %d, want 400", rec.Code)
	}
	stale := card
	stale.MeasuredAtMillis = 0
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{Pod: protocol.Pod{ID: "pod-stale", Slices: 1, MemoryMiB: 1024}, Card: stale}, "secret"); rec.Code != http.StatusConflict {
		t.Fatalf("stale card code = %d, want 409", rec.Code)
	}
}

func TestAdmissionRechecksSnapshotFreshnessAtCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	store, err := lease.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000},
		AllowRequestCards: true,
		Now: func() int64 {
			calls++
			if calls == 1 {
				return 1500
			}
			return 5000
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-stale-commit", Slices: 1, MemoryMiB: 1024},
		Card: testCard(),
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale commit code = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Leases) != 0 {
		t.Fatalf("stale commit persisted leases: %+v", snap.Leases)
	}
}
