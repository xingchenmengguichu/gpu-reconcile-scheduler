package admission

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdmissionRejectsDuplicateJSONKeys(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	body := `{"pod":{"id":"pod-1","slices":1,"memory_mib":1024},"pod":{"id":"pod-2","slices":1,"memory_mib":1024}}`
	req := httptest.NewRequest(http.MethodPost, "/admit", strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate-key status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
}

func TestLoadCallersFileRejectsDuplicateJSONKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "callers.json")
	data := `{"callers":[{"name":"collector","token":"token-a"}],"callers":[]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCallersFile(path); err == nil || !strings.Contains(err.Error(), "duplicate JSON key") {
		t.Fatalf("LoadCallersFile error = %v, want duplicate JSON key", err)
	}
}
