package extender

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/runtimeconfig"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func persistentTestState() runtimeconfig.State {
	return runtimeconfig.State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	}
}

func TestAdminRuntimeConfigPersistenceAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	storeOne, err := runtimeconfig.Open(path, persistentTestState())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	h1 := NewHandlerWithStore(reconcile.Gate{MarginMiB: 512, MaxAgeMillis: 10_000}, nil, storeOne)
	mux1 := h1.AdminMux("secret")
	req := httptest.NewRequest(http.MethodPut, "/admin/config", strings.NewReader(`{"margin_mib":256}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("X-Audit-Reason", "persist me")
	rec := httptest.NewRecorder()
	mux1.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body = %s", rec.Code, rec.Body.String())
	}

	overviewReq := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	overviewReq.Header.Set("Authorization", "Bearer secret")
	overviewRec := httptest.NewRecorder()
	mux1.ServeHTTP(overviewRec, overviewReq)
	if overviewRec.Code != http.StatusOK {
		t.Fatalf("overview status = %d body = %s", overviewRec.Code, overviewRec.Body.String())
	}
	overview := decodeAdminState(t, overviewRec)
	if overview["process_local"] != false {
		t.Fatalf("overview process_local = %v, want false", overview["process_local"])
	}
	persistence, _ := overview["persistence"].(string)
	if !strings.Contains(persistence, "file-backed") || !strings.Contains(persistence, "advisory") || !strings.Contains(persistence, "not replicated") {
		t.Fatalf("overview persistence = %q, want file-backed advisory lock and no replica claim", persistence)
	}

	storeTwo, err := runtimeconfig.Open(path, runtimeconfig.State{
		ReconcileEnabled: false,
		MarginMiB:        999,
		MaxAgeMillis:     1,
		Weights:          scoring.Weights{Interference: 1},
	})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	h2 := NewHandlerWithStore(reconcile.Gate{}, nil, storeTwo)
	mux2 := h2.AdminMux("secret")
	configReq := httptest.NewRequest(http.MethodGet, "/admin/config", nil)
	configReq.Header.Set("Authorization", "Bearer secret")
	configRec := httptest.NewRecorder()
	mux2.ServeHTTP(configRec, configReq)
	if configRec.Code != http.StatusOK {
		t.Fatalf("GET config status = %d body = %s", configRec.Code, configRec.Body.String())
	}
	config := decodeAdminState(t, configRec)
	if config["margin_mib"] != float64(256) || config["revision"] != float64(2) || config["max_age_ms"] != float64(10_000) {
		t.Fatalf("reloaded config = %v", config)
	}
	auditReq := httptest.NewRequest(http.MethodGet, "/admin/audit", nil)
	auditReq.Header.Set("Authorization", "Bearer secret")
	auditRec := httptest.NewRecorder()
	mux2.ServeHTTP(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET audit status = %d body = %s", auditRec.Code, auditRec.Body.String())
	}
	var auditBody struct {
		Entries []runtimeconfig.AuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(auditRec.Body.Bytes(), &auditBody); err != nil {
		t.Fatal(err)
	}
	if len(auditBody.Entries) != 1 || auditBody.Entries[0].Actor != "admin" ||
		auditBody.Entries[0].Reason != "persist me" || auditBody.Entries[0].Revision != 2 {
		t.Fatalf("reloaded audit entries = %+v", auditBody.Entries)
	}
	if strings.Contains(configRec.Body.String(), "secret") || strings.Contains(auditRec.Body.String(), "secret") {
		t.Fatal("config or audit response leaked admin token")
	}

	staleReq := httptest.NewRequest(http.MethodPut, "/admin/config", strings.NewReader(`{"margin_mib":128}`))
	staleReq.Header.Set("Authorization", "Bearer secret")
	staleReq.Header.Set("If-Match", `"1"`)
	staleRec := httptest.NewRecorder()
	mux2.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale PUT status = %d want 409", staleRec.Code)
	}
	if storeTwo.Snapshot().Revision != 2 || storeTwo.Snapshot().MarginMiB != 256 {
		t.Fatalf("stale PUT changed store: %+v", storeTwo.Snapshot())
	}
}

func TestAdminRuntimeConfigPersistenceFailureReturns500(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	store, err := runtimeconfig.Open(path, persistentTestState())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	h := NewHandlerWithStore(reconcile.Gate{}, nil, store)
	mux := h.AdminMux("secret")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/admin/config", bytes.NewReader([]byte(`{"margin_mib":128}`)))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("PUT status = %d, want 500; body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), path) {
		t.Fatalf("500 body leaked storage path: %q", rec.Body.String())
	}
	if got := h.store.Snapshot(); got.Revision != 1 || got.MarginMiB != 512 {
		t.Fatalf("failed PUT changed in-memory state: %+v", got)
	}
	if entries := h.store.Audit(); len(entries) != 0 {
		t.Fatalf("failed PUT appended audit entries: %+v", entries)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	retry := httptest.NewRequest(http.MethodPut, "/admin/config", bytes.NewReader([]byte(`{"margin_mib":128}`)))
	retry.Header.Set("Authorization", "Bearer secret")
	retryRec := httptest.NewRecorder()
	mux.ServeHTTP(retryRec, retry)
	if retryRec.Code != http.StatusOK {
		t.Fatalf("retry PUT status = %d, want 200; body = %s", retryRec.Code, retryRec.Body.String())
	}
	if got := h.store.Snapshot(); got.Revision != 2 || got.MarginMiB != 128 {
		t.Fatalf("retry state = %+v", got)
	}
}

func TestRunRejectsCorruptRuntimeConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":1`), 0o600); err != nil {
		t.Fatal(err)
	}
	err := Run(Options{Addr: "127.0.0.1:0", RuntimeConfigFile: path})
	if err == nil || !strings.Contains(err.Error(), "runtime config file") {
		t.Fatalf("Run error = %v, want runtime config file error", err)
	}
}
