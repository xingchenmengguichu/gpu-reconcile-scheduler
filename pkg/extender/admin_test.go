package extender

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestAdminTelemetryIngest(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	h.snapshotDir = t.TempDir()
	mux := h.AdminMux("secret")
	now := time.Now().UnixMilli()
	body, err := json.Marshal(map[string]any{
		"sampled_at_millis": now,
		"cards": []map[string]any{{
			"id": "card-a", "node": "node-a", "slice_count": 4,
			"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
			"sampled_at_millis": now,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-a", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	path := filepath.Join(h.snapshotDir, nodeFileName("node-a"))
	cards, _, err := telemetry.Load(path, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].Node != "node-a" {
		t.Fatalf("unexpected ingested cards: %+v", cards)
	}

	bad := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-b", bytes.NewReader(body))
	bad.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, bad)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("node mismatch status = %d, want 400", rec.Code)
	}

	unauthorized := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-a", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, unauthorized)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d, want 401", rec.Code)
	}

	traversal := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=../x", bytes.NewReader(body))
	traversal.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, traversal)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("path traversal status = %d, want 400", rec.Code)
	}
}

func TestAdminTelemetryRequiresDirectory(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	mux := h.AdminMux("secret")
	req := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-a", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestValidNodeName(t *testing.T) {
	for _, name := range []string{"node-a", "gpu-01.example.com"} {
		if !validNodeName(name) {
			t.Fatalf("%q should be valid", name)
		}
	}
	for _, name := range []string{"", "../x", "Node-A", "a..b", "-bad", "bad-", strings.Repeat("a", 254)} {
		if validNodeName(name) {
			t.Fatalf("%q should be invalid", name)
		}
	}
}

func TestAdminAuth(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/config", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/config", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status with token = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestAdminUpdate(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")
	body := []byte(`{"margin_mib":256,"weights":{"interference":2,"gap":1,"packing":0.5}}`)
	req := httptest.NewRequest(http.MethodPut, "/admin/config", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-Operator", "test")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	state := h.store.Snapshot()
	if state.MarginMiB != 256 || state.Weights.Interference != 2 || state.Revision != 2 {
		t.Fatalf("unexpected state: %+v", state)
	}
	if len(h.store.Audit()) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(h.store.Audit()))
	}

	var decoded map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["revision"] != float64(2) {
		t.Fatalf("response revision = %v", decoded["revision"])
	}
}

func TestAdminRejectsInvalid(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")
	body := []byte(`{"margin_mib":-1}`)
	req := httptest.NewRequest(http.MethodPut, "/admin/config", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestUI(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("content type = %q", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "Operator console") {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui/app.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("app.js status = %d, content type = %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestAdminIngestTokenCannotManageConfigOrAudit(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	h.snapshotDir = t.TempDir()
	mux := h.AdminMuxWithIngestToken("admin-secret", "ingest-secret")

	for _, route := range []struct {
		method, path string
		body         string
	}{
		{http.MethodGet, "/admin/config", ""},
		{http.MethodPut, "/admin/config", `{"margin_mib": 1}`},
		{http.MethodGet, "/admin/audit", ""},
	} {
		req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
		req.Header.Set("Authorization", "Bearer ingest-secret")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s with ingest token = %d, want 401", route.method, route.path, rec.Code)
		}
	}

	now := time.Now().UnixMilli()
	body, err := json.Marshal(map[string]any{
		"sampled_at_millis": now,
		"cards": []map[string]any{{
			"id": "card-a", "node": "node-a", "slice_count": 4,
			"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
			"sampled_at_millis": now,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-a", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer ingest-secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest token telemetry = %d, body = %s", rec.Code, rec.Body.String())
	}

	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "/admin/config", ""},
		{http.MethodGet, "/admin/audit", ""},
	} {
		req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
		req.Header.Set("Authorization", "Bearer admin-secret")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("admin token %s %s = %d, want 200", route.method, route.path, rec.Code)
		}
	}
}
