package extender

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminUpdateIgnoresOperatorHeaderForAuditActor(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")
	req := httptest.NewRequest(http.MethodPut, "/admin/config", bytes.NewReader([]byte(`{"margin_mib":128}`)))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-Operator", "spoofed-name")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	entries := h.store.Audit()
	if len(entries) != 1 || entries[0].Actor != "admin" {
		t.Fatalf("audit entries = %+v, want actor admin regardless of X-Operator", entries)
	}
}

func TestRunRejectsBusyAdminListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	err = Run(Options{
		Addr: "127.0.0.1:0", AdminAddr: listener.Addr().String(), AdminToken: "secret",
	})
	if err == nil || !strings.Contains(err.Error(), "listen admin") {
		t.Fatalf("Run with busy admin address err = %v, want listen admin error", err)
	}
}

func TestRunRejectsMissingAdminTLSFiles(t *testing.T) {
	dir := t.TempDir()
	err := Run(Options{
		Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminToken: "secret",
		AdminTLSCert: filepath.Join(dir, "missing.crt"),
		AdminTLSKey:  filepath.Join(dir, "missing.key"),
	})
	if err == nil || !strings.Contains(err.Error(), "load admin TLS certificate") {
		t.Fatalf("Run with missing admin TLS files err = %v, want load certificate error", err)
	}
}
