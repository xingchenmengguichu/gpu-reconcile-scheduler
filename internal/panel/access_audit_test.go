package panel

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

func TestPanelAccessAuditRecordsRolesAndDeniedRequests(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	rbacPath := writeRBACTestFile(t, map[string]struct{ role, password string }{
		"viewer-user":   {"viewer", "viewer-pass"},
		"operator-user": {"operator", "operator-pass"},
		"admin-user":    {"admin", "admin-pass"},
	})
	accessPath := filepath.Join(t.TempDir(), "access-audit.jsonl")
	server := newTestServer(t, admission.server.URL, func(cfg *Config) {
		cfg.RBACFile = rbacPath
		cfg.AccessAuditLogPath = accessPath
	})
	handler := server.Handler()

	if rec := serve(handler, http.MethodGet, "/overview"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated overview = %d, want 401", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/api/overview", "viewer-user", "viewer-pass"); rec.Code != http.StatusOK {
		t.Fatalf("viewer overview = %d, want 200", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/api/events", "viewer-user", "viewer-pass"); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer events = %d, want 403", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/overview", "operator-user", "operator-pass"); rec.Code != http.StatusOK {
		t.Fatalf("operator overview = %d, want 200", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/overview", "admin-user", "admin-pass"); rec.Code != http.StatusOK {
		t.Fatalf("admin overview = %d, want 200", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/alerts/confirm?action=secret-handle-value", "operator-user", "operator-pass"); rec.Code != http.StatusOK {
		t.Fatalf("operator confirmation page = %d, want 200", rec.Code)
	}
	if rec := serve(handler, http.MethodGet, "/healthz"); rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200", rec.Code)
	}
	if rec := serve(handler, http.MethodGet, "/static/app.js"); rec.Code != http.StatusOK {
		t.Fatalf("public app.js = %d, want 200 so the login page can load its script", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/static/app.js", "viewer-user", "viewer-pass"); rec.Code != http.StatusOK {
		t.Fatalf("authenticated app.js = %d, want 200", rec.Code)
	}

	records, err := operations.Read(accessPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 6 {
		t.Fatalf("access records = %d, want 6: %+v", len(records), records)
	}
	type expectation struct {
		actor  string
		role   string
		target string
		status string
	}
	expected := map[string]expectation{
		"anonymous|/overview":           {"anonymous", "anonymous", "/overview", "denied"},
		"viewer-user|/api/overview":     {"viewer-user", "viewer", "/api/overview", "ok"},
		"viewer-user|/api/events":       {"viewer-user", "viewer", "/api/events", "denied"},
		"operator-user|/overview":       {"operator-user", "operator", "/overview", "ok"},
		"admin-user|/overview":          {"admin-user", "admin", "/overview", "ok"},
		"operator-user|/alerts/confirm": {"operator-user", "operator", "/alerts/confirm", "ok"},
	}
	for _, record := range records {
		if record.Action != "panel.access" || record.Scope != "panel-access" || record.Source != "api" || record.Command != "panel" {
			t.Fatalf("access record contract = %+v", record)
		}
		key := record.Actor + "|" + record.Target
		want, ok := expected[key]
		if !ok {
			t.Fatalf("unexpected access record %q: %+v", key, record)
		}
		if record.Role != want.role || record.Status != want.status {
			t.Fatalf("access record %q = role %q status %q, want %q/%q", key, record.Role, record.Status, want.role, want.status)
		}
		if len(record.Output) != 2 || !strings.HasPrefix(record.Output[0], "method=") || !strings.HasPrefix(record.Output[1], "http_status=") {
			t.Fatalf("access record %q output = %v", key, record.Output)
		}
	}
	raw, err := os.ReadFile(accessPath)
	if err != nil {
		t.Fatal(err)
	}
	rawText := string(raw)
	for _, forbidden := range []string{testBearer, "secret-handle-value", "action=", "viewer-pass", "operator-pass", "admin-pass"} {
		if strings.Contains(rawText, forbidden) {
			t.Fatalf("access audit leaked %q: %s", forbidden, rawText)
		}
	}
}

func TestAccessAuditConfigRejectsPathCollisions(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	operationsPath := filepath.Join(dir, "operations.jsonl")
	confirmationPath := filepath.Join(dir, "confirmations.json")
	outboxPath := filepath.Join(dir, "outbox.json")
	if _, err := New(Config{
		AdmissionURL:       admission.server.URL,
		Timeout:            time.Second,
		OperationsLogPath:  operationsPath,
		AccessAuditLogPath: operationsPath,
	}); err == nil {
		t.Fatal("access audit accepted the operations log path")
	}
	if _, err := New(Config{
		AdmissionURL:       admission.server.URL,
		Timeout:            time.Second,
		OperationsLogPath:  operationsPath,
		ConfirmationFile:   confirmationPath,
		AlertOutboxPath:    outboxPath,
		AccessAuditLogPath: confirmationPath,
	}); err == nil {
		t.Fatal("access audit accepted the confirmation file path")
	}
}
