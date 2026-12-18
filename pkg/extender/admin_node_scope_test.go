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
)

func TestParseAdminAuthConfigIngestNodeScope(t *testing.T) {
	valid := []byte(`{"identities":[{"name":"collector-a","role":"ingest","token":"token-a","nodes":["node-a","node-b"]}]}`)
	config, err := ParseAdminAuthConfig(valid)
	if err != nil {
		t.Fatalf("ParseAdminAuthConfig: %v", err)
	}
	if len(config.Identities) != 1 || len(config.Identities[0].Nodes) != 2 ||
		config.Identities[0].Nodes[0] != "node-a" || config.Identities[0].Nodes[1] != "node-b" {
		t.Fatalf("unexpected nodes: %+v", config.Identities)
	}
	unscoped := []byte(`{"identities":[{"name":"collector","role":"ingest","token":"token-c"}]}`)
	if config, err := ParseAdminAuthConfig(unscoped); err != nil || config.Identities[0].Nodes != nil {
		t.Fatalf("unscoped ingest identity rejected or populated: config=%+v err=%v", config, err)
	}

	secret := "super-secret-ingest-token-8a1c"
	invalid := []string{
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":[]}]}`,
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":[""]}]}`,
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":["node-a","node-a"]}]}`,
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":["Node-A"]}]}`,
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":["../node"]}]}`,
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":["node a"]}]}`,
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":["` + strings.Repeat("a", 254) + `"]}]}`,
		`{"identities":[{"name":"collector","role":"ingest","token":"` + secret + `","nodes":[1]}]}`,
		`{"identities":[{"name":"viewer","role":"viewer","token":"` + secret + `","nodes":["node-a"]}]}`,
		`{"identities":[{"name":"operator","role":"operator","token":"` + secret + `","nodes":["node-a"]}]}`,
		`{"identities":[{"name":"root","role":"admin","token":"` + secret + `","nodes":["node-a"]}]}`,
	}
	for _, input := range invalid {
		if _, err := ParseAdminAuthConfig([]byte(input)); err == nil {
			t.Fatalf("ParseAdminAuthConfig accepted %s", input)
		} else if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked token: %v", err)
		}
	}
}

func TestAdminTelemetryEnforcesIngestNodeScope(t *testing.T) {
	config := AdminAuthConfig{Identities: []AdminIdentity{
		{Name: "collector-a", Role: AdminRoleIngest, Token: "ingest-a-token", Nodes: []string{"node-a"}},
		{Name: "collector-b", Role: AdminRoleIngest, Token: "ingest-b-token", Nodes: []string{"node-b"}},
		{Name: "collector-all", Role: AdminRoleIngest, Token: "ingest-all-token"},
		{Name: "root", Role: AdminRoleAdmin, Token: "root-token"},
	}}
	postTelemetry := func(t *testing.T, mux http.Handler, token, node string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node="+node, bytes.NewReader(adminTelemetryRequestBody(t, node)))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	newMux := func(t *testing.T) (*Handler, http.Handler) {
		t.Helper()
		h := NewHandler(reconcile.Gate{}, nil)
		h.snapshotDir = t.TempDir()
		mux, err := h.AdminMuxWithAuthConfig(config, "legacy-admin", "legacy-ingest")
		if err != nil {
			t.Fatalf("AdminMuxWithAuthConfig: %v", err)
		}
		return h, mux
	}

	t.Run("allowed node", func(t *testing.T) {
		_, mux := newMux(t)
		if rec := postTelemetry(t, mux, "ingest-a-token", "node-a"); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("out of scope node rejected", func(t *testing.T) {
		h, mux := newMux(t)
		rec := postTelemetry(t, mux, "ingest-a-token", "node-b")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "node-a") || strings.Contains(rec.Body.String(), "ingest-a-token") {
			t.Fatalf("403 body leaked scope or token: %q", rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(h.snapshotDir, nodeFileName("node-b"))); !os.IsNotExist(err) {
			t.Fatalf("rejected node wrote a snapshot file: %v", err)
		}
	})

	t.Run("other scoped identity rejected", func(t *testing.T) {
		_, mux := newMux(t)
		if rec := postTelemetry(t, mux, "ingest-b-token", "node-a"); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("unscoped named ingest and legacy tokens stay compatible", func(t *testing.T) {
		for _, tc := range []struct{ token, node string }{
			{"ingest-all-token", "node-a"},
			{"ingest-all-token", "node-c"},
			{"legacy-ingest", "node-c"},
			{"legacy-admin", "node-c"},
			{"root-token", "node-c"},
		} {
			_, mux := newMux(t)
			if rec := postTelemetry(t, mux, tc.token, tc.node); rec.Code != http.StatusOK {
				t.Fatalf("token %s node %s status = %d, want 200; body = %s", tc.token, tc.node, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("unauthenticated stays 401", func(t *testing.T) {
		_, mux := newMux(t)
		req := httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-b", bytes.NewReader(adminTelemetryRequestBody(t, "node-b")))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
}

func TestAdminAuthConfigNodeScopeDoesNotLeakInOverview(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	config := AdminAuthConfig{Identities: []AdminIdentity{
		{Name: "ops", Role: AdminRoleOperator, Token: "ops-token"},
		{Name: "collector", Role: AdminRoleIngest, Token: "collector-token", Nodes: []string{"node-secret-name"}},
	}}
	mux, err := h.AdminMuxWithAuthConfig(config, "", "")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer ops-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.Body.String(), "node-secret-name") || strings.Contains(rec.Body.String(), "collector-token") {
		t.Fatalf("overview leaked identity scope or token: %s", rec.Body.String())
	}
}
