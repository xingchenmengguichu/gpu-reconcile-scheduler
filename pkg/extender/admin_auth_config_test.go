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
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func namedAdminAuthConfig() AdminAuthConfig {
	return AdminAuthConfig{Identities: []AdminIdentity{
		{Name: "viewer-one", Role: AdminRoleViewer, Token: "viewer-tok-1"},
		{Name: "ops", Role: AdminRoleOperator, Token: "ops-tok-1"},
		{Name: "collector", Role: AdminRoleIngest, Token: "ingest-tok-1"},
		{Name: "root", Role: AdminRoleAdmin, Token: "root-tok-1"},
	}}
}

func adminTelemetryRequestBody(t *testing.T, node string) []byte {
	t.Helper()
	now := time.Now().UnixMilli()
	body, err := json.Marshal(map[string]any{
		"sampled_at_millis": now,
		"cards": []map[string]any{{
			"id": "card-a", "node": node, "slice_count": 4,
			"memory_mib": 8192, "free_mib": 6144, "used_mib": 2048,
			"sampled_at_millis": now,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func assertAdminSecurityHeaders(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	for header, want := range map[string]string{
		"Cache-Control":                "no-store",
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "no-referrer",
		"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
		"Cross-Origin-Resource-Policy": "same-origin",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("admin header %s = %q, want %q", header, got, want)
		}
	}
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("plain HTTP admin HSTS = %q, want empty", got)
	}
}

func TestAdminAuthConfigRoleMethodMatrix(t *testing.T) {
	telemetryBody := adminTelemetryRequestBody(t, "node-a")
	routes := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "config get", method: http.MethodGet, path: "/admin/config"},
		{name: "config put", method: http.MethodPut, path: "/admin/config", body: `{"margin_mib":128}`},
		{name: "audit get", method: http.MethodGet, path: "/admin/audit"},
		{name: "overview get", method: http.MethodGet, path: "/admin/overview"},
		{name: "telemetry post", method: http.MethodPost, path: "/admin/telemetry?node=node-a", body: string(telemetryBody)},
	}
	roles := []struct {
		name   string
		token  string
		status map[string]int
	}{
		{
			name: "viewer", token: "viewer-tok-1",
			status: map[string]int{
				"config get": http.StatusOK, "config put": http.StatusForbidden,
				"audit get": http.StatusOK, "overview get": http.StatusOK,
				"telemetry post": http.StatusForbidden,
			},
		},
		{
			name: "operator", token: "ops-tok-1",
			status: map[string]int{
				"config get": http.StatusOK, "config put": http.StatusOK,
				"audit get": http.StatusOK, "overview get": http.StatusOK,
				"telemetry post": http.StatusForbidden,
			},
		},
		{
			name: "ingest", token: "ingest-tok-1",
			status: map[string]int{
				"config get": http.StatusForbidden, "config put": http.StatusForbidden,
				"audit get": http.StatusForbidden, "overview get": http.StatusForbidden,
				"telemetry post": http.StatusOK,
			},
		},
		{
			name: "admin", token: "root-tok-1",
			status: map[string]int{
				"config get": http.StatusOK, "config put": http.StatusOK,
				"audit get": http.StatusOK, "overview get": http.StatusOK,
				"telemetry post": http.StatusOK,
			},
		},
	}
	for _, role := range roles {
		for _, route := range routes {
			t.Run(role.name+"/"+route.name, func(t *testing.T) {
				h := NewHandler(reconcile.Gate{}, nil)
				h.snapshotDir = t.TempDir()
				mux, err := h.AdminMuxWithAuthConfig(namedAdminAuthConfig(), "", "")
				if err != nil {
					t.Fatalf("AdminMuxWithAuthConfig: %v", err)
				}
				req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				req.Header.Set("Authorization", "Bearer "+role.token)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				want := role.status[route.name]
				if rec.Code != want {
					t.Fatalf("status = %d, want %d; body = %s", rec.Code, want, rec.Body.String())
				}
				assertAdminSecurityHeaders(t, rec)
			})
		}
	}
}

func TestAdminAuthConfigUnauthorizedAndForbidden(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	h.snapshotDir = t.TempDir()
	mux, err := h.AdminMuxWithAuthConfig(namedAdminAuthConfig(), "", "")
	if err != nil {
		t.Fatalf("AdminMuxWithAuthConfig: %v", err)
	}
	routes := []struct{ method, path string }{
		{http.MethodGet, "/admin/config"},
		{http.MethodPut, "/admin/config"},
		{http.MethodGet, "/admin/audit"},
		{http.MethodGet, "/admin/overview"},
		{http.MethodPost, "/admin/telemetry?node=node-a"},
	}
	for _, route := range routes {
		for _, authorization := range []string{"", "Bearer wrong-token", "Basic dXNlcjpwYXNz", "Bearer viewer-tok-1 extra"} {
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(`{}`))
			if authorization != "" {
				req.Header.Set("Authorization", authorization)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s auth %q status = %d, want 401", route.method, route.path, authorization, rec.Code)
			}
			assertAdminSecurityHeaders(t, rec)
			if strings.Contains(rec.Body.String(), "wrong-token") || strings.Contains(rec.Body.String(), "viewer-tok-1") {
				t.Fatalf("401 body leaked a token: %q", rec.Body.String())
			}
		}
	}

	req := httptest.NewRequest(http.MethodPut, "/admin/config", strings.NewReader(`{"margin_mib":128}`))
	req.Header.Set("Authorization", "Bearer viewer-tok-1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer PUT config status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	assertAdminSecurityHeaders(t, rec)
	if h.store.Snapshot().Revision != 1 || len(h.store.Audit()) != 0 {
		t.Fatalf("forbidden update changed store: revision=%d audit=%d", h.store.Snapshot().Revision, len(h.store.Audit()))
	}

	req = httptest.NewRequest(http.MethodGet, "/admin/config", nil)
	req.Header.Set("Authorization", "Bearer ingest-tok-1")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ingest GET config status = %d, want 403", rec.Code)
	}
}

func TestAdminAuthConfigAuditActorUsesIdentityName(t *testing.T) {
	h := newTestHandler()
	mux, err := h.AdminMuxWithAuthConfig(namedAdminAuthConfig(), "legacy-admin", "legacy-ingest")
	if err != nil {
		t.Fatalf("AdminMuxWithAuthConfig: %v", err)
	}
	cases := []struct {
		name   string
		token  string
		status int
		actor  string
	}{
		{name: "operator identity", token: "ops-tok-1", status: http.StatusOK, actor: "ops"},
		{name: "admin identity", token: "root-tok-1", status: http.StatusOK, actor: "root"},
		{name: "legacy admin", token: "legacy-admin", status: http.StatusOK, actor: "admin"},
		{name: "viewer denied", token: "viewer-tok-1", status: http.StatusForbidden},
		{name: "ingest denied", token: "ingest-tok-1", status: http.StatusForbidden},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(h.store.Audit())
			req := httptest.NewRequest(http.MethodPut, "/admin/config", strings.NewReader(`{"margin_mib":128}`))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("X-Operator", "spoofed-identity")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.status, rec.Body.String())
			}
			entries := h.store.Audit()
			if tc.status != http.StatusOK {
				if len(entries) != before {
					t.Fatalf("denied update appended audit entries: %+v", entries)
				}
				return
			}
			if len(entries) != before+1 {
				t.Fatalf("audit entries = %d, want %d", len(entries), before+1)
			}
			if entries[len(entries)-1].Actor != tc.actor {
				t.Fatalf("audit actor = %q, want %q (entry %d)", entries[len(entries)-1].Actor, tc.actor, i)
			}
		})
	}
}

func TestAdminAuthConfigLegacyTokenUnion(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, nil)
	h.snapshotDir = t.TempDir()
	mux, err := h.AdminMuxWithAuthConfig(namedAdminAuthConfig(), "legacy-admin", "legacy-ingest")
	if err != nil {
		t.Fatalf("AdminMuxWithAuthConfig: %v", err)
	}
	for _, path := range []string{"/admin/config", "/admin/audit", "/admin/overview"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer legacy-admin")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("legacy admin GET %s = %d, want 200; body = %s", path, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer legacy-admin")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	body := decodeAdminState(t, rec)
	access, ok := body["access"].(map[string]any)
	if !ok || access["role"] != "admin" || access["can_write"] != true {
		t.Fatalf("legacy admin overview access = %v, want admin/can_write true", body["access"])
	}

	req = httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer ops-tok-1")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	body = decodeAdminState(t, rec)
	access, ok = body["access"].(map[string]any)
	if !ok || access["role"] != "operator" || access["can_write"] != true {
		t.Fatalf("operator overview access = %v, want operator/can_write true", body["access"])
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/telemetry?node=node-a", bytes.NewReader(adminTelemetryRequestBody(t, "node-a")))
	req.Header.Set("Authorization", "Bearer legacy-ingest")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy ingest telemetry = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer legacy-ingest")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("legacy ingest overview = %d, want 403", rec.Code)
	}
}

func TestAdminOverviewAccessAndFormPolicy(t *testing.T) {
	cases := []struct {
		name      string
		token     string
		wantRole  string
		wantWrite bool
	}{
		{name: "viewer", token: "viewer-tok-1", wantRole: "viewer", wantWrite: false},
		{name: "operator", token: "ops-tok-1", wantRole: "operator", wantWrite: true},
		{name: "admin", token: "root-tok-1", wantRole: "admin", wantWrite: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(reconcile.Gate{MarginMiB: 512}, nil)
			mux, err := h.AdminMuxWithAuthConfig(namedAdminAuthConfig(), "", "")
			if err != nil {
				t.Fatalf("AdminMuxWithAuthConfig: %v", err)
			}
			req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("overview status = %d, body = %s", rec.Code, rec.Body.String())
			}
			assertAdminSecurityHeaders(t, rec)
			body := decodeAdminState(t, rec)
			access, ok := body["access"].(map[string]any)
			if !ok || access["role"] != tc.wantRole || access["can_write"] != tc.wantWrite {
				t.Fatalf("access = %v, want role %q can_write %v", body["access"], tc.wantRole, tc.wantWrite)
			}
			if body["form_policy"] != "legacy" {
				t.Fatalf("form_policy = %v, want legacy", body["form_policy"])
			}
			for _, key := range []string{"config", "revision", "process_local", "persistence", "health", "readiness", "telemetry", "inventory", "version", "started_at", "capabilities"} {
				if _, present := body[key]; !present {
					t.Fatalf("overview missing existing field %q: %v", key, body)
				}
			}
			for _, identity := range namedAdminAuthConfig().Identities {
				if strings.Contains(rec.Body.String(), identity.Token) {
					t.Fatalf("overview leaked token for identity %q", identity.Name)
				}
			}
		})
	}

	strict := NewHandler(reconcile.Gate{MarginMiB: 512}, nil)
	if err := strict.ConfigureFormPolicy(feasibility.FormPolicyStrict); err != nil {
		t.Fatalf("ConfigureFormPolicy: %v", err)
	}
	strictMux, err := strict.AdminMuxWithAuthConfig(namedAdminAuthConfig(), "", "")
	if err != nil {
		t.Fatalf("AdminMuxWithAuthConfig: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer viewer-tok-1")
	rec := httptest.NewRecorder()
	strictMux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("strict overview status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := decodeAdminState(t, rec)
	if body["form_policy"] != "strict" {
		t.Fatalf("strict form_policy = %v, want strict", body["form_policy"])
	}
	access := body["access"].(map[string]any)
	if access["role"] != "viewer" || access["can_write"] != false {
		t.Fatalf("strict viewer access = %v, want viewer/can_write false", access)
	}

	legacy := newTestHandler()
	legacyMux := legacy.AdminMux("secret")
	req = httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	legacyMux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy overview status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body = decodeAdminState(t, rec)
	access = body["access"].(map[string]any)
	if access["role"] != "admin" || access["can_write"] != true || body["form_policy"] != "legacy" {
		t.Fatalf("legacy overview access/form_policy = %v/%v, want admin/true/legacy", body["access"], body["form_policy"])
	}
}

func TestParseAdminAuthConfigRejectsInvalid(t *testing.T) {
	secret := "super-secret-token-9f3a"
	identityJSON := func(name, role, token string) string {
		return `{"identities":[{"name":"` + name + `","role":"` + role + `","token":"` + token + `"}]}`
	}
	validObject := identityJSON("ops", "operator", secret)
	cases := []struct {
		name  string
		input string
	}{
		{name: "missing identities", input: `{}`},
		{name: "empty identities", input: `{"identities":[]}`},
		{name: "unknown role", input: identityJSON("ops", "superuser", secret)},
		{name: "missing role", input: identityJSON("ops", "", secret)},
		{name: "empty name", input: identityJSON("", "admin", secret)},
		{name: "whitespace name", input: identityJSON(" ops", "admin", secret)},
		{name: "oversized name", input: identityJSON(strings.Repeat("a", maxAdminIdentityNameBytes+1), "admin", secret)},
		{name: "reserved admin name", input: identityJSON("admin", "admin", secret)},
		{name: "reserved startup name", input: identityJSON("startup", "admin", secret)},
		{name: "reserved unknown name", input: identityJSON("unknown", "admin", secret)},
		{name: "newline in name", input: identityJSON(`ops\n`, "admin", secret)},
		{name: "non-ascii name", input: identityJSON("操作员", "admin", secret)},
		{name: "empty token", input: identityJSON("ops", "admin", "")},
		{name: "whitespace token", input: identityJSON("ops", "admin", " "+secret)},
		{name: "oversized token", input: identityJSON("ops", "admin", strings.Repeat("t", maxAdminIdentityTokenBytes+1))},
		{name: "duplicate name", input: `{"identities":[{"name":"ops","role":"admin","token":"` + secret + `"},{"name":"ops","role":"viewer","token":"other-token"}]}`},
		{name: "duplicate token", input: `{"identities":[{"name":"ops","role":"admin","token":"` + secret + `"},{"name":"other","role":"viewer","token":"` + secret + `"}]}`},
		{name: "unknown top-level field", input: `{"identities":[{"name":"ops","role":"admin","token":"` + secret + `"}],"extra":true}`},
		{name: "unknown identity field", input: `{"identities":[{"name":"ops","role":"admin","token":"` + secret + `","tenants":["team"]}]}`},
		{name: "trailing object", input: validObject + `{}`},
		{name: "trailing bytes", input: validObject + ` garbage`},
		{name: "trailing array", input: validObject + ` []`},
		{name: "non object", input: `[]`},
		{name: "malformed", input: `{"identities":[`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseAdminAuthConfig([]byte(tc.input)); err == nil {
				t.Fatalf("ParseAdminAuthConfig accepted %q", tc.input)
			} else if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked token: %v", err)
			}
		})
	}
	if err := ValidateAdminAuthConfig(AdminAuthConfig{}); err == nil {
		t.Fatal("ValidateAdminAuthConfig accepted zero identities")
	}
	if err := ValidateAdminAuthConfig(namedAdminAuthConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestParseAdminAuthConfigValidAndOversized(t *testing.T) {
	valid := []byte(`{"identities":[{"name":"ops","role":"operator","token":"ops-token"},{"name":"root","role":"admin","token":"root-token"}]}`)
	config, err := ParseAdminAuthConfig(valid)
	if err != nil {
		t.Fatalf("ParseAdminAuthConfig: %v", err)
	}
	if len(config.Identities) != 2 || config.Identities[0].Name != "ops" || config.Identities[0].Role != AdminRoleOperator || config.Identities[1].Role != AdminRoleAdmin {
		t.Fatalf("unexpected config: %+v", config)
	}
	// Trailing whitespace is still one JSON object.
	if _, err := ParseAdminAuthConfig(append(append([]byte{}, valid...), []byte(" \n\t")...)); err != nil {
		t.Fatalf("trailing whitespace rejected: %v", err)
	}
	oversized := append(append([]byte{}, valid...), bytes.Repeat([]byte(" "), maxAdminAuthConfigBytes)...)
	if _, err := ParseAdminAuthConfig(oversized); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("oversized config error = %v, want larger-than error", err)
	}
}

func TestLoadAdminAuthConfigFile(t *testing.T) {
	dir := t.TempDir()
	validPath := filepath.Join(dir, "identities.json")
	valid := `{"identities":[{"name":"ops","role":"operator","token":"ops-token"}]}`
	if err := os.WriteFile(validPath, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadAdminAuthConfig(validPath)
	if err != nil {
		t.Fatalf("LoadAdminAuthConfig: %v", err)
	}
	if len(config.Identities) != 1 || config.Identities[0].Name != "ops" {
		t.Fatalf("loaded config = %+v", config)
	}
	if _, err := LoadAdminAuthConfig(""); err == nil {
		t.Fatal("LoadAdminAuthConfig accepted an empty path")
	}
	if _, err := LoadAdminAuthConfig(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("LoadAdminAuthConfig accepted a missing file")
	}
	largePath := filepath.Join(dir, "large.json")
	if err := os.WriteFile(largePath, bytes.Repeat([]byte(" "), maxAdminAuthConfigBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAdminAuthConfig(largePath); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("oversized file error = %v, want larger-than error", err)
	}
	badPath := filepath.Join(dir, "bad.json")
	secret := "secret-token-should-not-leak-7c2e"
	if err := os.WriteFile(badPath, []byte(`{"identities":[{"name":"ops","role":"superuser","token":"`+secret+`"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAdminAuthConfig(badPath); err == nil {
		t.Fatal("LoadAdminAuthConfig accepted an unknown role")
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked token: %v", err)
	}
}

func TestAdminMuxWithAuthConfigRejectsDuplicateTokens(t *testing.T) {
	config := namedAdminAuthConfig()
	configToken := config.Identities[0].Token
	cases := []struct {
		name         string
		config       AdminAuthConfig
		adminToken   string
		ingestToken  string
		wantErrorSub string
	}{
		{name: "config and legacy admin", config: config, adminToken: configToken},
		{name: "config and legacy ingest", config: config, ingestToken: configToken},
		{name: "legacy admin and legacy ingest", config: config, adminToken: "same-legacy-token", ingestToken: "same-legacy-token"},
		{name: "invalid direct config", config: AdminAuthConfig{Identities: []AdminIdentity{{Name: "ops", Role: AdminRole("bogus"), Token: "token-a"}}}},
		{name: "no credentials", config: AdminAuthConfig{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHandler()
			handler, err := h.AdminMuxWithAuthConfig(tc.config, tc.adminToken, tc.ingestToken)
			if err == nil || handler != nil {
				t.Fatalf("AdminMuxWithAuthConfig = (%v, %v), want nil handler and error", handler, err)
			}
			if strings.Contains(err.Error(), configToken) || strings.Contains(err.Error(), "same-legacy-token") {
				t.Fatalf("error leaked token: %v", err)
			}
		})
	}

	h := newTestHandler()
	mux, err := h.AdminMuxWithAuthConfig(AdminAuthConfig{}, "legacy-admin", "legacy-ingest")
	if err != nil {
		t.Fatalf("legacy-only new mux rejected: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/config", nil)
	req.Header.Set("Authorization", "Bearer legacy-admin")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy-only admin status = %d, want 200", rec.Code)
	}
}

func TestRunRejectsInvalidAdminAuthConfig(t *testing.T) {
	dir := t.TempDir()
	badRole := filepath.Join(dir, "bad-role.json")
	secret := "cli-secret-token-should-not-leak-4b1d"
	if err := os.WriteFile(badRole, []byte(`{"identities":[{"name":"ops","role":"superuser","token":"`+secret+`"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(dir, "duplicate.json")
	if err := os.WriteFile(duplicate, []byte(`{"identities":[{"name":"ops","role":"operator","token":"shared-token"},{"name":"root","role":"admin","token":"shared-token"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	trailing := filepath.Join(dir, "trailing.json")
	if err := os.WriteFile(trailing, []byte(`{"identities":[{"name":"ops","role":"operator","token":"ops-token"}]}{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	valid := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(valid, []byte(`{"identities":[{"name":"ops","role":"operator","token":"ops-token"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		opts Options
	}{
		{name: "missing file", opts: Options{Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminAuthConfig: filepath.Join(dir, "missing.json")}},
		{name: "malformed role", opts: Options{Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminAuthConfig: badRole}},
		{name: "duplicate config token", opts: Options{Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminAuthConfig: duplicate}},
		{name: "trailing json", opts: Options{Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminAuthConfig: trailing}},
		{name: "duplicate legacy union token", opts: Options{Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", AdminAuthConfig: valid, AdminToken: "ops-token"}},
		{name: "config without admin addr", opts: Options{Addr: "127.0.0.1:0", AdminAuthConfig: valid}},
		{name: "admin addr without credentials", opts: Options{Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Run(tc.opts)
			if err == nil {
				t.Fatal("Run accepted invalid admin auth options")
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("Run error leaked token: %v", err)
			}
		})
	}

	err := Run(Options{
		Addr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0",
		AdminAuthConfig: valid,
		AdminTLSCert:    filepath.Join(dir, "missing.crt"),
		AdminTLSKey:     filepath.Join(dir, "missing.key"),
	})
	if err == nil || !strings.Contains(err.Error(), "load admin TLS certificate") {
		t.Fatalf("Run with valid auth config and missing TLS files err = %v, want load certificate error", err)
	}
}
