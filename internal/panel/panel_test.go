package panel

import (
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testBearer = "panel-test-bearer-7d3c1a"
	testNowMS  = int64(1_000_000)
)

type recordedRequest struct {
	method   string
	path     string
	rawQuery string
	auth     string
}

type fakeAdmission struct {
	mu       sync.Mutex
	requests []recordedRequest
	handlers map[string]http.HandlerFunc
	server   *httptest.Server
}

func newFakeAdmission(t *testing.T, handlers map[string]http.HandlerFunc) *fakeAdmission {
	t.Helper()
	fake := &fakeAdmission{handlers: handlers}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.requests = append(fake.requests, recordedRequest{
			method:   r.Method,
			path:     r.URL.Path,
			rawQuery: r.URL.RawQuery,
			auth:     r.Header.Get("Authorization"),
		})
		fake.mu.Unlock()
		handler, ok := fake.handlers[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeAdmission) recorded() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

func requireBearer(token string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func jsonHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

func standardHandlers(token string) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"/readyz": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
		"/status":  requireBearer(token, jsonHandler(standardStatusJSON)),
		"/cards":   requireBearer(token, jsonHandler(standardCardsJSON)),
		"/catalog": requireBearer(token, jsonHandler(standardCatalogJSON)),
		"/events": requireBearer(token, func(w http.ResponseWriter, r *http.Request) {
			limit := 100
			if raw := r.URL.Query().Get("limit"); raw != "" {
				if _, err := io.WriteString(w, ""); err != nil {
					return
				}
				limit = atoiForTest(raw, 100)
			}
			all := standardEvents()
			if limit < len(all) {
				all = all[len(all)-limit:]
			}
			writeJSONForTest(w, map[string]any{"events": all})
		}),
	}
}

func atoiForTest(raw string, fallback int) int {
	value := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return fallback
		}
		value = value*10 + int(r-'0')
		if value > 1_000_000 {
			return fallback
		}
	}
	if value == 0 {
		return fallback
	}
	return value
}

func writeJSONForTest(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

const standardStatusJSON = `{
  "epoch": 4,
  "revision": 9,
  "holder": "node-a",
  "audit_sequence": 12,
  "live": 2,
  "terminal": 1,
  "leases": [
    {
      "id": "lease-b", "pod_id": "pod-b", "pod_uid": "uid-b", "node": "node-a", "card_id": "node-a/card-a",
      "state": "active", "start_millis": 5000, "last_active_millis": 6000, "memory_mib": 2048, "slices": 2,
      "tenant": "demo", "request_id": "req-b",
      "transition_history": [
        {"sequence": 2, "from_state": "pending", "to_state": "active", "operation": "activate", "at_millis": 5500, "request_id": "req-activate"},
        {"sequence": 1, "to_state": "pending", "operation": "reserve", "at_millis": 5000, "request_id": "req-reserve"}
      ]
    },
    {
      "id": "lease-c", "pod_id": "pod-c", "node": "node-a", "card_id": "node-a/card-c",
      "state": "pending", "start_millis": 7000, "last_active_millis": 7000, "memory_mib": 512, "slices": 1,
      "tenant": "demo"
    },
    {
      "id": "lease-a", "pod_id": "pod-a", "node": "node-b", "card_id": "node-b/card-b",
      "state": "released", "start_millis": 1000, "end_millis": 2000, "last_active_millis": 1500,
      "memory_mib": 1024, "slices": 1, "tenant": "demo"
    }
  ]
}`

const standardCardsJSON = `{
  "cards": [
    {
      "id": "node-a/card-a", "node": "node-a", "zone": "zone-a", "uuid": "GPU-AAAA", "pci_address": "0000:01:00.0",
      "form": "timeslice", "slice_count": 4, "used_slices": 1, "memory_mib": 8192,
      "declared_free_mib": 6144, "measured_free_mib": 4096, "measured_used_mib": 4096,
      "measured_at_millis": 999000, "stale": false, "declared_source": "static-capacity",
      "declared_sampled_at_millis": 998000, "live_leases": 1
    },
    {
      "id": "node-a/card-b", "node": "node-a", "zone": "zone-a", "uuid": "GPU-BBBB", "pci_address": "0000:02:00.0",
      "form": "whole", "slice_count": 1, "used_slices": 0, "memory_mib": 4096,
      "declared_free_mib": 2048, "measured_free_mib": 2048, "measured_used_mib": 2048,
      "measured_at_millis": 900000, "stale": true, "declared_source": "allocator",
      "declared_sampled_at_millis": 899000, "live_leases": 0
    }
  ]
}`

const standardCatalogJSON = `{
  "catalog": {
    "generated_at_millis": 1000000,
    "entries": [
      {
        "cluster": "local", "node": "node-a", "zone": "zone-a", "card_id": "node-a/card-a",
        "uuid": "GPU-AAAA", "pci_address": "0000:01:00.0", "form": "timeslice", "status": "ok",
        "declared_present": true, "measured_present": true, "declared_stale": false,
        "measured_stale": false, "stale": false, "declared_free_mib": 6144,
        "measured_free_mib": 4096, "measured_used_mib": 4096, "gap_mib": 2048,
        "available_free_mib": 4096, "declared_free_slices": 3, "measured_used_slices": 2,
        "measured_slice_known": true, "available_free_slices": 2, "lease_slices": 2,
        "lease_memory_mib": 4096, "lease_memory_difference_mib": 0, "lease_slice_difference": 0
      }
    ],
    "differences": [
      {
        "kind": "measured_exceeds_lease", "cluster": "local", "node": "node-a",
        "card_id": "node-a/card-b", "resource": "memory_mib", "catalog": 2048
      }
    ],
    "summary": {
      "total": 1, "ok": 1, "stale": 0, "missing_declared": 0, "missing_measured": 0,
      "conflicts": 0, "available_free_mib": 4096, "positive_gap_entries": 1,
      "superseded_declared": 0, "superseded_measured": 0
    }
  }
}`

func standardEvents() []auditEvent {
	return []auditEvent{
		{Sequence: 1, AtMillis: 1000, Kind: "admit", Outcome: "ok", Caller: "owner", LeaseID: "lease-1"},
		{Sequence: 2, AtMillis: 2000, Kind: "reserve", Outcome: "ok", Caller: "owner", LeaseID: "lease-2"},
		{Sequence: 3, AtMillis: 3000, Kind: "activate", Outcome: "ok", Caller: "owner", LeaseID: "lease-2"},
		{Sequence: 4, AtMillis: 4000, Kind: "complete", Outcome: "ok", Caller: "observer", LeaseID: "lease-1"},
		{Sequence: 5, AtMillis: 5000, Kind: "admit", Outcome: "error", Caller: "owner", Reason: "stale telemetry"},
		{Sequence: 6, AtMillis: 6000, Kind: "reserve", Outcome: "ok", Caller: "owner", LeaseID: "lease-3"},
	}
}

func newTestServer(t *testing.T, admissionURL string, mutate ...func(*Config)) *Server {
	t.Helper()
	cfg := Config{
		AdmissionURL: admissionURL,
		Token:        testBearer,
		Timeout:      2 * time.Second,
		Now:          func() time.Time { return time.UnixMilli(testNowMS) },
	}
	for _, apply := range mutate {
		apply(&cfg)
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(server.CloseIdleConnections)
	return server
}

func serve(handler http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, nil)
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return value
}

func TestPagesAssetsAndSecurityHeaders(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	redirects := map[string]struct {
		title string
		h1    string
	}{
		"/":           {"Overview", "<h1>Overview</h1>"},
		"/overview":   {"Overview", "<h1>Overview</h1>"},
		"/leases":     {"Leases", "<h1>Leases</h1>"},
		"/cards":      {"Cards", "<h1>Cards</h1>"},
		"/catalog":    {"Catalog", "<h1>Catalog reconciliation</h1>"},
		"/topology":   {"Topology", "<h1>Nodes and zones</h1>"},
		"/components": {"Components", "<h1>Components</h1>"},
		"/events":     {"Events / Audit", "<h1>Events / Audit</h1>"},
		"/operations": {"Operations", "<h1>Operations</h1>"},
	}
	cspDirectives := []string{
		"default-src 'self'",
		"script-src 'self'",
		"style-src 'self'",
		"connect-src 'self'",
		"base-uri 'none'",
		"form-action 'none'",
		"frame-ancestors 'none'",
		"object-src 'none'",
	}
	for path, expected := range redirects {
		rec := serve(handler, http.MethodGet, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", path, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want text/html", path, ct)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"<title>" + expected.title + " · Read-only panel</title>",
			expected.h1,
			`href="/static/style.css"`,
			`src="/static/app.js"`,
			`data-page="`,
			`href="/overview"`,
			`href="/leases"`,
			`href="/cards"`,
			`href="/catalog"`,
			`href="/topology"`,
			`href="/components"`,
			`href="/events"`,
			`href="/operations"`,
			`Read-only`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("GET %s body is missing %q", path, want)
			}
		}
		if strings.Contains(body, testBearer) {
			t.Errorf("GET %s body leaked the admission token", path)
		}
		for _, directive := range cspDirectives {
			if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, directive) {
				t.Errorf("GET %s CSP %q is missing %q", path, csp, directive)
			}
		}
		for header, want := range map[string]string{
			"X-Content-Type-Options":       "nosniff",
			"X-Frame-Options":              "DENY",
			"Referrer-Policy":              "no-referrer",
			"Cache-Control":                "no-store",
			"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
			"Cross-Origin-Resource-Policy": "same-origin",
		} {
			if got := rec.Header().Get(header); got != want {
				t.Errorf("GET %s %s = %q, want %q", path, header, got, want)
			}
		}
		if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
			t.Errorf("GET %s plain HTTP HSTS = %q, want empty", path, got)
		}
		if got := rec.Header().Get("Authorization"); got != "" {
			t.Errorf("GET %s response has Authorization header %q", path, got)
		}
	}

	assets := []struct {
		path        string
		contentType string
		contains    string
	}{
		{"/static/app.js", "javascript", "textContent"},
		{"/static/style.css", "text/css", "prefers-color-scheme"},
	}
	for _, asset := range assets {
		rec := serve(handler, http.MethodGet, asset.path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", asset.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, asset.contentType) {
			t.Errorf("GET %s Content-Type = %q, want %q", asset.path, ct, asset.contentType)
		}
		if !strings.Contains(rec.Body.String(), asset.contains) {
			t.Errorf("GET %s body is missing %q", asset.path, asset.contains)
		}
		if strings.Contains(rec.Body.String(), testBearer) {
			t.Errorf("GET %s leaked the admission token", asset.path)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("GET %s missing CSP", asset.path)
		}
	}

	headRec := serve(handler, http.MethodHead, "/overview")
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD /overview status = %d", headRec.Code)
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /overview body = %q, want empty", headRec.Body.String())
	}
	if headRec.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD /overview did not set Content-Length")
	}

	health := serve(handler, http.MethodGet, "/healthz")
	if health.Code != http.StatusOK || !strings.Contains(health.Body.String(), `"status":"ok"`) {
		t.Fatalf("GET /healthz = %d %s", health.Code, health.Body.String())
	}

	tlsRec := httptest.NewRecorder()
	tlsReq := httptest.NewRequest(http.MethodGet, "/overview", nil)
	tlsReq.TLS = &tls.ConnectionState{}
	handler.ServeHTTP(tlsRec, tlsReq)
	if got := tlsRec.Header().Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Fatalf("TLS HSTS = %q, want max-age=31536000", got)
	}
}

func TestPagesIncludeAccessibleLandmarksAndControls(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	pages := []struct {
		path    string
		heading string
		current string
	}{
		{"/overview", "<h1>Overview</h1>", `href="/overview" class="active" aria-current="page"`},
		{"/leases", "<h1>Leases</h1>", `href="/leases" class="active" aria-current="page"`},
		{"/cards", "<h1>Cards</h1>", `href="/cards" class="active" aria-current="page"`},
		{"/catalog", "<h1>Catalog reconciliation</h1>", `href="/catalog" class="active" aria-current="page"`},
		{"/topology", "<h1>Nodes and zones</h1>", `href="/topology" class="active" aria-current="page"`},
		{"/components", "<h1>Components</h1>", `href="/components" class="active" aria-current="page"`},
		{"/events", "<h1>Events / Audit</h1>", `href="/events" class="active" aria-current="page"`},
		{"/operations", "<h1>Operations</h1>", `href="/operations" class="active" aria-current="page"`},
	}
	buttonTag := regexp.MustCompile(`(?s)<button[^>]*>`)
	for _, page := range pages {
		rec := serve(handler, http.MethodGet, page.path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", page.path, rec.Code)
		}
		body := rec.Body.String()
		for _, required := range []string{
			`<html lang="en">`,
			`<meta name="viewport" content="width=device-width, initial-scale=1">`,
			`<a class="skip-link" href="#main">Skip to content</a>`,
			`<header class="site-header">`,
			`<span class="brand-mark" aria-hidden="true">GR</span>`,
			`<nav class="site-nav" aria-label="Panel pages">`,
			`<main id="main" class="page">`,
			`<footer class="site-footer">`,
			`id="page-status" class="status-region" role="status" aria-live="polite"`,
			`<label class="toggle"><input type="checkbox" id="auto-refresh"> Auto-refresh (15 s)</label>`,
			`<button type="button" id="refresh-button" class="button">Refresh</button>`,
			page.heading,
			page.current,
		} {
			if !strings.Contains(body, required) {
				t.Errorf("GET %s is missing accessibility hook %q", page.path, required)
			}
		}
		if got := strings.Count(body, "<h1>"); got != 1 {
			t.Errorf("GET %s has %d h1 headings, want 1", page.path, got)
		}
		if got := strings.Count(body, `aria-current="page"`); got != 1 {
			t.Errorf("GET %s has %d current navigation markers, want 1", page.path, got)
		}
		if got := strings.Count(body, `<nav class="site-nav"`); got != 1 {
			t.Errorf("GET %s has %d navigation landmarks, want 1", page.path, got)
		}
		labels := strings.Count(body, "<label")
		controls := strings.Count(body, "<input") + strings.Count(body, "<select") + strings.Count(body, "<textarea")
		if labels < controls {
			t.Errorf("GET %s has %d labels for %d form controls", page.path, labels, controls)
		}
		for _, tag := range buttonTag.FindAllString(body, -1) {
			if !strings.Contains(tag, `type="button"`) && !strings.Contains(tag, `type="submit"`) {
				t.Errorf("GET %s has a button without an explicit type: %s", page.path, tag)
			}
		}
		for _, forbidden := range []string{"<iframe", "<object", "<embed", `target="_blank"`, " tabindex=\"1"} {
			if strings.Contains(strings.ToLower(body), forbidden) {
				t.Errorf("GET %s contains forbidden markup %q", page.path, forbidden)
			}
		}
	}
	for path, required := range map[string]string{
		"/leases": "<label>State",
		"/events": "<label>Page size",
	} {
		rec := serve(handler, http.MethodGet, path)
		if !strings.Contains(rec.Body.String(), required) {
			t.Errorf("GET %s is missing labeled control %q", path, required)
		}
	}
}

func TestUnknownPathsAndReadOnlyMethods(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	for _, path := range []string{"/nope", "/static/missing.js", "/api/unknown", "/api/leases/"} {
		rec := serve(handler, http.MethodGet, path)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", path, rec.Code)
		}
		if strings.HasPrefix(path, "/api/") {
			decoded := decodeBody[errorResponse](t, rec)
			if decoded.Error != "not_found" {
				t.Errorf("GET %s error = %q, want not_found", path, decoded.Error)
			}
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("GET %s missing CSP header", path)
		}
	}

	paths := []string{
		"/api/overview", "/api/leases", "/api/leases/lease-a", "/api/cards", "/api/catalog", "/api/topology", "/api/events",
		"/api/components", "/api/operations", "/api/operations/example", "/overview", "/catalog", "/topology", "/operations", "/healthz", "/static/app.js", "/static/style.css",
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, path := range paths {
			rec := serve(handler, method, path)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s status = %d, want 405", method, path, rec.Code)
				continue
			}
			if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
				t.Errorf("%s %s Allow = %q, want GET, HEAD", method, path, allow)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s %s missing security headers", method, path)
			}
			if strings.HasPrefix(path, "/api/") {
				decoded := decodeBody[errorResponse](t, rec)
				if decoded.Error != "method_not_allowed" {
					t.Errorf("%s %s error = %q, want method_not_allowed", method, path, decoded.Error)
				}
			}
		}
	}
	if requests := admission.recorded(); len(requests) != 0 {
		t.Fatalf("read-only method rejections reached admission: %+v", requests)
	}
}

func TestEmbeddedAssetsAvoidHTMLInjection(t *testing.T) {
	appJS, err := assets.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	styleCSS, err := assets.ReadFile("static/style.css")
	if err != nil {
		t.Fatal(err)
	}
	layout, err := assets.ReadFile("templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	pages, err := assets.ReadFile("templates/pages.html")
	if err != nil {
		t.Fatal(err)
	}
	js := string(appJS)
	for _, forbidden := range []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function",
		"Authorization", "Bearer", "localStorage", "sessionStorage", `method: "PUT"`, `method: "PATCH"`, `method: "DELETE"`,
	} {
		if strings.Contains(js, forbidden) {
			t.Errorf("app.js contains forbidden pattern %q", forbidden)
		}
	}
	postMethods := strings.Count(js, `method: 'POST'`) + strings.Count(js, `method: "POST"`)
	if postMethods != 1 || !strings.Contains(js, `postForm('/alerts/confirm'`) {
		t.Errorf("app.js must use exactly one POST helper targeting /alerts/confirm; got %d POST methods", postMethods)
	}
	for _, required := range []string{
		"textContent", "method: 'GET'", "fetchJSON", "URLSearchParams",
		"AbortController", "isCurrent", "setAttribute('role', 'alert')",
	} {
		if !strings.Contains(js, required) {
			t.Errorf("app.js is missing %q", required)
		}
	}
	if strings.Contains(string(styleCSS), "url(http") || strings.Contains(string(styleCSS), "@import") {
		t.Error("style.css references external resources")
	}
	html := string(layout) + string(pages)
	scriptTag := regexp.MustCompile(`(?i)<script\b[^>]*>`)
	for _, tag := range scriptTag.FindAllString(html, -1) {
		if !strings.Contains(strings.ToLower(tag), " src=") {
			t.Errorf("templates contain an inline script tag: %s", tag)
		}
	}
	for _, forbidden := range []string{"onclick=", "onload=", "onerror=", "javascript:", " style="} {
		if strings.Contains(strings.ToLower(html), forbidden) {
			t.Errorf("templates contain forbidden inline pattern %q", forbidden)
		}
	}
}

func TestScriptInjectionPayloadsAreEncodedInJSON(t *testing.T) {
	payload := `<img src=x onerror=alert(1)><script>alert("x")</script>`
	handlers := standardHandlers(testBearer)
	handlers["/status"] = requireBearer(testBearer, jsonHandler(`{"epoch":1,"revision":1,"leases":[{"id":"lease-x","pod_id":`+
		mustJSONString(payload)+`,"node":"node-a","card_id":"card-a","state":"active","start_millis":1,"last_active_millis":1,"memory_mib":1,"slices":1,"tenant":`+
		mustJSONString(payload)+`}]}`))
	handlers["/events"] = requireBearer(testBearer, jsonHandler(`{"events":[{"sequence":1,"at_millis":1,"kind":"admit","reason":`+
		mustJSONString(payload)+`}]}`))
	handlers["/cards"] = requireBearer(testBearer, jsonHandler(`{"cards":[]}`))
	admission := newFakeAdmission(t, handlers)
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()

	for _, path := range []string{"/api/leases", "/api/leases/lease-x", "/api/events"} {
		rec := serve(handler, http.MethodGet, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", path, rec.Code, rec.Body.String())
		}
		raw := rec.Body.String()
		if strings.Contains(raw, "<img") || strings.Contains(raw, "<script") {
			t.Errorf("GET %s response contains raw HTML payload: %s", path, raw)
		}
	}
	leasesRec := serve(handler, http.MethodGet, "/api/leases")
	leases := decodeBody[leaseListResponse](t, leasesRec)
	if len(leases.Leases) != 1 || leases.Leases[0].PodID != payload || leases.Leases[0].Tenant != payload {
		t.Fatalf("decoded lease = %+v, want original payload text", leases.Leases)
	}
	eventsRec := serve(handler, http.MethodGet, "/api/events")
	events := decodeBody[eventsResponse](t, eventsRec)
	if len(events.Events) != 1 || events.Events[0].Reason != payload {
		t.Fatalf("decoded events = %+v, want original payload text", events.Events)
	}
}

func mustJSONString(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func TestConfigValidation(t *testing.T) {
	if _, err := NormalizeBaseURL(""); err == nil {
		t.Error("empty URL accepted")
	}
	for _, raw := range []string{"ftp://example.test", "http://", "http://user:pass@example.test", "http://example.test/path?x=1", "http://example.test/#frag", "http:opaque"} {
		if _, err := NormalizeBaseURL(raw); err == nil {
			t.Errorf("NormalizeBaseURL(%q) accepted", raw)
		}
	}
	normalized, err := NormalizeBaseURL("  HTTPS://Example.Test/admission/  ")
	if err != nil {
		t.Fatalf("NormalizeBaseURL valid: %v", err)
	}
	if normalized != "https://Example.Test/admission" {
		t.Fatalf("NormalizeBaseURL = %q", normalized)
	}

	if _, err := ValidateComponent("bad name", "http://example.test"); err == nil {
		t.Error("component name with space accepted")
	}
	if _, err := ValidateComponent("bad/name", "http://example.test"); err == nil {
		t.Error("component name with slash accepted")
	}
	if _, err := ValidateComponent("ok-name_1", "ftp://example.test"); err == nil {
		t.Error("component with ftp URL accepted")
	}
	component, err := ValidateComponent("admission", "http://127.0.0.1:8080/")
	if err != nil || component.Name != "admission" || component.URL != "http://127.0.0.1:8080" {
		t.Fatalf("ValidateComponent = %+v, %v", component, err)
	}

	invalid := []Config{
		{AdmissionURL: "", Timeout: time.Second},
		{AdmissionURL: "ftp://127.0.0.1:8080", Timeout: time.Second},
		{AdmissionURL: "http://127.0.0.1:8080", Timeout: 0},
		{AdmissionURL: "http://127.0.0.1:8080", Token: "line\nbreak", Timeout: time.Second},
		{AdmissionURL: "http://127.0.0.1:8080", Timeout: time.Second, Components: []Component{{Name: "a", URL: "http://127.0.0.1:1"}, {Name: "a", URL: "http://127.0.0.1:2"}}},
		{AdmissionURL: "http://127.0.0.1:8080", Timeout: time.Second, Components: []Component{{Name: "a", URL: "ftp://127.0.0.1:1"}}},
		{AdmissionURL: "http://127.0.0.1:8080", Timeout: time.Second, CAFile: "ca.pem"},
	}
	for index, cfg := range invalid {
		if _, err := New(cfg); err == nil {
			t.Errorf("invalid config %d was accepted: %+v", index, cfg)
		}
	}

	caDir := t.TempDir()
	badCA := filepath.Join(caDir, "bad.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{AdmissionURL: "https://127.0.0.1:8080", CAFile: badCA, Timeout: time.Second}); err == nil || !strings.Contains(err.Error(), "no certificates") {
		t.Fatalf("bad CA error = %v", err)
	}
	if _, err := New(Config{AdmissionURL: "https://127.0.0.1:8080", CAFile: filepath.Join(caDir, "missing.pem"), Timeout: time.Second}); err == nil {
		t.Fatal("missing CA file accepted")
	}
}

func TestHTTPSAdmissionWithCA(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/status":
			_, _ = io.WriteString(w, `{"leases":[]}`)
		case "/cards":
			_, _ = io.WriteString(w, `{"cards":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caPath, pemData, 0o600); err != nil {
		t.Fatal(err)
	}
	trusted := newTestServer(t, server.URL, func(cfg *Config) { cfg.CAFile = caPath })
	rec := serve(trusted.Handler(), http.MethodGet, "/api/overview")
	if rec.Code != http.StatusOK {
		t.Fatalf("trusted HTTPS overview = %d %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody[overviewResponse](t, rec); body.Degraded {
		t.Fatalf("trusted HTTPS overview degraded = %v", body.DegradedReasons)
	}
	untrusted := newTestServer(t, server.URL)
	rec = serve(untrusted.Handler(), http.MethodGet, "/api/overview")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("untrusted HTTPS overview = %d, want 502", rec.Code)
	}
	if decoded := decodeBody[errorResponse](t, rec); decoded.Error != "upstream_unreachable" {
		t.Fatalf("untrusted HTTPS error = %q, want upstream_unreachable", decoded.Error)
	}
}
