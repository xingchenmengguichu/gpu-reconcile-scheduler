package extender

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

func TestAdminOverviewStatus(t *testing.T) {
	const adminToken = "admin-overview-token-should-not-leak"
	now := time.Now().UnixMilli()
	h := NewHandler(reconcile.Gate{MarginMiB: 512, MaxAgeMillis: 10_000}, nil)
	dir := t.TempDir()
	h.snapshotPath = filepath.Join(dir, "snapshot.json")
	if err := telemetry.WriteFile(h.snapshotPath, telemetry.Snapshot{
		SampledAtMillis: now,
		Cards: []telemetry.Card{
			{ID: "card-fresh", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, FreeMiB: 4096, UsedMiB: 4096, SampledAtMillis: now},
			{ID: "card-stale", Node: "node-a", SliceCount: 4, MemoryMiB: 8192, FreeMiB: 4096, UsedMiB: 4096, SampledAtMillis: now - 60_000},
		},
	}); err != nil {
		t.Fatal(err)
	}
	h.inventoryPath = filepath.Join(dir, "inventory.json")
	inventory := `{"sampled_at_millis":` + strconv.FormatInt(now, 10) +
		`,"pods":[{"uid":"uid-1","card":"card-fresh","slices":1,"memory_mib":1024}]}`
	if err := os.WriteFile(h.inventoryPath, []byte(inventory), 0o600); err != nil {
		t.Fatal(err)
	}
	h.topologyPolicy = map[string]any{"mode": "binpack"}
	mux := h.AdminMux(adminToken)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status = %d, body = %s", rec.Code, rec.Body.String())
	}
	for header, want := range map[string]string{
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("overview header %s = %q, want %q", header, got, want)
		}
	}
	if strings.Contains(rec.Body.String(), adminToken) {
		t.Fatal("overview leaked the admin token")
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["process_local"] != true {
		t.Fatalf("process_local = %v, want true", body["process_local"])
	}
	persistence, _ := body["persistence"].(string)
	if !strings.Contains(persistence, "process-local") || !strings.Contains(persistence, "resets on restart") {
		t.Fatalf("persistence = %q, want process-local resets on restart", persistence)
	}
	if body["revision"] != float64(1) {
		t.Fatalf("revision = %v, want 1", body["revision"])
	}
	config, ok := body["config"].(map[string]any)
	if !ok || config["revision"] != float64(1) || config["margin_mib"] != float64(512) || config["max_age_ms"] != float64(10_000) {
		t.Fatalf("config = %v, want effective snapshot at revision 1", body["config"])
	}
	if _, ok := config["weights"].(map[string]any); !ok {
		t.Fatalf("config weights = %v, want weights object", config["weights"])
	}
	readiness, ok := body["readiness"].(map[string]any)
	if !ok || readiness["ready"] != true || readiness["state"] != "ready" {
		t.Fatalf("readiness = %v, want ready", body["readiness"])
	}
	telemetryBody, ok := body["telemetry"].(map[string]any)
	if !ok || telemetryBody["configured"] != true || telemetryBody["state"] != "ok" ||
		telemetryBody["source"] != "snapshot" ||
		telemetryBody["fresh_cards"] != float64(1) || telemetryBody["stale_cards"] != float64(1) {
		t.Fatalf("telemetry = %v, want snapshot with 1 fresh and 1 stale card", body["telemetry"])
	}
	if age, ok := telemetryBody["age_ms"].(float64); !ok || age < 0 {
		t.Fatalf("telemetry age_ms = %v, want non-negative number", telemetryBody["age_ms"])
	}
	if _, present := telemetryBody["last_error"]; present {
		t.Fatalf("telemetry unexpectedly reported error: %v", telemetryBody["last_error"])
	}
	inventoryBody, ok := body["inventory"].(map[string]any)
	if !ok || inventoryBody["configured"] != true || inventoryBody["state"] != "ok" || inventoryBody["pods"] != float64(1) {
		t.Fatalf("inventory = %v, want 1 pod", body["inventory"])
	}
	topology, ok := body["topology_policy"].(map[string]any)
	if !ok || topology["mode"] != "binpack" {
		t.Fatalf("topology_policy = %v, want mode binpack", body["topology_policy"])
	}
}

func TestAdminOverviewUnconfiguredAndDegraded(t *testing.T) {
	mux := newTestHandler().AdminMux("secret")
	req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, present := body["topology_policy"]; present {
		t.Fatalf("nil topology_policy should be omitted, got %v", body["topology_policy"])
	}
	telemetryBody := body["telemetry"].(map[string]any)
	if telemetryBody["configured"] != false || telemetryBody["state"] != "disabled" || telemetryBody["source"] != "none" {
		t.Fatalf("telemetry = %v, want unconfigured", telemetryBody)
	}
	readiness := body["readiness"].(map[string]any)
	if readiness["ready"] != true || readiness["state"] != "ready" {
		t.Fatalf("readiness without requireTelemetry = %v, want ready", readiness)
	}

	required := NewHandler(reconcile.Gate{MarginMiB: 512}, nil)
	required.requireTelemetry = true
	rec = adminRequest(t, required.AdminMux("secret"), http.MethodGet, "/admin/overview", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("required overview status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body = decodeAdminState(t, rec)
	readiness = body["readiness"].(map[string]any)
	if readiness["ready"] != false || readiness["state"] != "not_ready" ||
		!strings.Contains(readiness["reason"].(string), "no telemetry source configured") {
		t.Fatalf("required readiness = %v, want not ready with missing source reason", readiness)
	}

	broken := NewHandler(reconcile.Gate{MarginMiB: 512}, nil)
	dir := t.TempDir()
	broken.snapshotPath = filepath.Join(dir, "missing.json")
	broken.inventoryPath = filepath.Join(dir, "missing-inventory.json")
	rec = adminRequest(t, broken.AdminMux("secret"), http.MethodGet, "/admin/overview", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("broken overview status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body = decodeAdminState(t, rec)
	telemetryBody = body["telemetry"].(map[string]any)
	if telemetryBody["configured"] != true || telemetryBody["state"] != "error" || telemetryBody["last_error"] == nil || telemetryBody["last_error"] == "" {
		t.Fatalf("broken telemetry = %v, want configured with last_error", telemetryBody)
	}
	inventoryBody := body["inventory"].(map[string]any)
	if inventoryBody["configured"] != true || inventoryBody["state"] != "error" || inventoryBody["last_error"] == nil || inventoryBody["last_error"] == "" {
		t.Fatalf("broken inventory = %v, want configured with last_error", inventoryBody)
	}
	readiness = body["readiness"].(map[string]any)
	if readiness["ready"] != false || readiness["state"] != "not_ready" {
		t.Fatalf("broken readiness = %v, want not ready", readiness)
	}
}

func TestAdminOverviewMethodAndAuth(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMuxWithIngestToken("secret", "ingest-secret")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/overview", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("overview without token status = %d, want 401", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("unauthorized overview Cache-Control = %q, want no-store", got)
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer ingest-secret")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("overview with ingest token status = %d, want 401", rec.Code)
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := adminRequest(t, mux, method, "/admin/overview", "")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /admin/overview status = %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != http.MethodGet {
			t.Fatalf("%s /admin/overview Allow = %q, want GET", method, allow)
		}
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
		{http.MethodGet, "/admin/overview", ""},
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
