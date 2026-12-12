package extender

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
	body := []byte(`{"margin_mib":256,"weights":{"interference":2,"accounting":1,"fragmentation":0.5}}`)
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
