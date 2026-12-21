package extender

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestUIAssetsAndHeaders(t *testing.T) {
	const adminToken = "admin-token-should-not-appear-9f3a"
	h := newTestHandler()
	mux := h.AdminMux(adminToken)

	assets := []struct {
		path        string
		contentType string
	}{
		{"/ui", "text/html"},
		{"/ui/", "text/html"},
		{"/ui/index.html", "text/html"},
		{"/ui/app.js", "javascript"},
		{"/ui/style.css", "text/css"},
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
	for _, asset := range assets {
		t.Run(asset.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, asset.path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, asset.contentType) {
				t.Fatalf("content type = %q, want %q", ct, asset.contentType)
			}
			body := rec.Body.String()
			if strings.TrimSpace(body) == "" {
				t.Fatal("asset body is empty")
			}
			if strings.Contains(body, adminToken) {
				t.Fatal("asset reflected the admin token")
			}
			csp := rec.Header().Get("Content-Security-Policy")
			for _, directive := range cspDirectives {
				if !strings.Contains(csp, directive) {
					t.Errorf("CSP %q is missing %q", csp, directive)
				}
			}
			for header, want := range map[string]string{
				"X-Content-Type-Options": "nosniff",
				"X-Frame-Options":        "DENY",
				"Referrer-Policy":        "no-referrer",
				"Cache-Control":          "no-store",
			} {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}

	headRec := httptest.NewRecorder()
	mux.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/ui", nil))
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD /ui status = %d, want 200", headRec.Code)
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /ui body = %q, want empty", headRec.Body.String())
	}
	if headRec.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD /ui did not set Content-Length")
	}

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/ui"},
		{http.MethodPut, "/ui/app.js"},
		{http.MethodDelete, "/ui/style.css"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s status = %d, want 405", tc.method, tc.path, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("%s %s Allow = %q, want %q", tc.method, tc.path, allow, "GET, HEAD")
		}
	}

	for _, path := range []string{"/ui/unknown.js", "/ui/app.js/extra", "/ui/missing.css"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", path, rec.Code)
		}
	}

	// The console shell stays available without the token and never reflects it.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ui", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui with token status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), adminToken) {
		t.Fatal("console HTML reflected the admin token")
	}
}

func TestUIAssetsAreOfflineAndInjectionSafe(t *testing.T) {
	assets := map[string]string{}
	for name, file := range map[string]string{
		"index.html": "ui/index.html",
		"app.js":     "ui/app.js",
		"style.css":  "ui/style.css",
	} {
		data, err := uiFS.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		assets[name] = string(data)
	}

	for name, body := range assets {
		lower := strings.ToLower(body)
		if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") {
			t.Errorf("%s references an external URL", name)
		}
		if strings.Contains(lower, "//cdn") {
			t.Errorf("%s references a CDN", name)
		}
	}

	index := assets["index.html"]
	for _, forbidden := range []string{`style=`, "javascript:"} {
		if strings.Contains(strings.ToLower(index), forbidden) {
			t.Errorf("index.html contains inline %q", forbidden)
		}
	}
	if strings.Count(index, "<script") != 1 || !strings.Contains(index, `<script src="/ui/app.js"></script>`) {
		t.Error("index.html should load exactly one local script")
	}
	if !strings.Contains(index, `<link rel="stylesheet" href="/ui/style.css">`) {
		t.Error("index.html should load the local stylesheet")
	}
	if regexp.MustCompile(`(?i)\son[a-z]+\s*=`).MatchString(index) {
		t.Error("index.html contains an inline event handler")
	}
	if regexp.MustCompile(`(?i)<input id="token"[^>]*\bvalue=`).MatchString(index) {
		t.Error("token input should not be prefilled")
	}

	requiredIDs := []string{
		`id="status"`, `id="token"`, `id="connect"`, `id="disconnect"`,
		`id="enabled"`, `id="margin"`, `id="max_age"`,
		`id="w_interference"`, `id="w_gap"`, `id="w_packing"`,
		`id="audit_reason"`, `id="save"`, `id="reload"`, `id="revision"`, `id="audit"`,
		`id="overview-card"`, `id="refresh-status"`, `id="access-badge"`,
		`id="overview-refreshed"`, `id="overview-config"`, `id="overview-health"`,
		`id="overview-revision"`, `id="overview-ready"`, `id="overview-ready-cell"`,
		`id="overview-ready-reason"`, `id="overview-telemetry-item"`,
		`id="overview-telemetry-state"`, `id="overview-telemetry"`, `id="overview-inventory-item"`,
		`id="overview-inventory-state"`, `id="overview-inventory"`,
		`id="overview-topology-row"`, `id="overview-topology"`,
		`id="overview-form-policy-row"`, `id="overview-form-policy"`,
		`id="overview-error"`, `id="overview-telemetry-error"`, `id="overview-inventory-error"`,
		`id="settings-readonly"`, `id="settings-readonly-note"`, `id="audit-card"`,
	}
	for _, fragment := range requiredIDs {
		if !strings.Contains(index, fragment) {
			t.Errorf("index.html is missing %s", fragment)
		}
	}
	requiredMarkup := []string{
		`lang="en"`,
		`name="viewport"`,
		`role="switch"`,
		`aria-checked="false"`,
		`aria-labelledby="enabled-label"`,
		`role="status"`,
		`aria-live="polite"`,
		`tabindex="-1"`,
		`<fieldset id="settings-fields"`,
		`for="margin"`, `for="max_age"`, `for="w_interference"`, `for="w_gap"`, `for="w_packing"`,
		`for="audit_reason"`, `maxlength="200"`, `id="audit_reason-help"`,
		`process-local; resets on restart`,
		`aria-labelledby="overview-title"`,
		`id="overview-persistence"`,
		`aria-controls="overview-card audit-card"`,
		`aria-describedby="overview-telemetry-error"`,
		`aria-describedby="overview-inventory-error"`,
		`<th scope="col" id="audit-col-reason">Reason</th>`,
		`<th scope="col" id="audit-col-changes">Changes</th>`,
		`colspan="6"`,
		`Metrics remain on the scheduling API listener, not this admin listener.`,
	}
	for _, fragment := range requiredMarkup {
		if !strings.Contains(index, fragment) {
			t.Errorf("index.html is missing %s", fragment)
		}
	}
	if strings.Contains(index, `href="/metrics"`) {
		t.Error("index.html links to /metrics on the admin listener")
	}

	js := assets["app.js"]
	for _, forbidden := range []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write",
		"eval(", "new Function", "localStorage", "console.",
	} {
		if strings.Contains(js, forbidden) {
			t.Errorf("app.js contains forbidden pattern %q", forbidden)
		}
	}
	if regexp.MustCompile(`\.value\s*=\s*(activeToken|readStoredToken\(\)|stored|sessionStorage)`).MatchString(js) {
		t.Error("app.js writes the token back into a DOM value")
	}
	for _, required := range []string{
		"textContent", "sessionStorage", "Authorization", "AbortController",
		"aria-checked", "/admin/config", "/admin/audit", "/admin/overview",
		`cache: "no-store"`, `credentials: "same-origin"`, "JSON.stringify",
		`addEventListener("submit"`,
		"If-Match", "X-Audit-Reason", "error.status === 409",
		"Your edits are kept", "confirmRiskyChanges", "window.confirm",
		"disable the gate", "set max sample age to 0",
		"item.changes", "item.reason", "cell-label",
		"refreshStatus", "Refresh status", "refreshOverview", "renderAudit",
		"beforeunload", "confirmDiscard", "Discard unsaved changes",
		"normalizeReason", "can_write", "form_policy", "renderAccess",
		"formatWeightSummary", "formatDurationMs", "formatTopology", "formatFormPolicy",
		"overviewTelemetryState", "overviewInventoryState", "overviewHealth",
		"has-error", "overviewFormPolicy", "overviewRefreshed",
		"auto-refresh", "visibilitychange", "stopAutoRefresh", "scheduleAutoRefresh",
		"flowSectionMeta", "truncated",
	} {
		if !strings.Contains(js, required) {
			t.Errorf("app.js is missing %q", required)
		}
	}
	if strings.Contains(js, "operator console") {
		t.Error("app.js still hardcodes the operator console audit reason")
	}
	if strings.Contains(js, `"X-Audit-Reason": "operator console"`) {
		t.Error("app.js still hardcodes the audit reason header")
	}
	// Conflict handling must keep the current local edits instead of refilling
	// the form from the server response.
	conflictBlock := regexp.MustCompile(`(?s)error\.status === 409.*?return;`).FindString(js)
	if conflictBlock == "" || strings.Contains(conflictBlock, "fillState") {
		t.Error("409 conflict handling should preserve edits without refilling state")
	}
	confirmBlock := regexp.MustCompile(`(?s)function confirmRiskyChanges\(result\).*?\n  \}`).FindString(js)
	if confirmBlock == "" || !strings.Contains(confirmBlock, "window.confirm") {
		t.Error("risky changes must pass through window.confirm")
	}
	idPattern := regexp.MustCompile(`getElementById\("([^"]+)"\)`)
	matches := idPattern.FindAllStringSubmatch(js, -1)
	if len(matches) == 0 {
		t.Fatal("app.js does not look up any element by id")
	}
	for _, match := range matches {
		if !strings.Contains(index, `id="`+match[1]+`"`) {
			t.Errorf("app.js references missing element id %q", match[1])
		}
	}

	css := assets["style.css"]
	for _, required := range []string{
		"@media (prefers-color-scheme: dark)",
		"@media (max-width: 560px)",
		":focus-visible",
		"[hidden]",
		"prefers-reduced-motion",
		`input[role="switch"]`,
		"input[type=\"text\"]",
		".overview-grid",
		".card-tools",
		".overview-item.has-error",
		".overview-error",
		".reason-field",
		`.badge[data-state="error"]`,
		`.badge[data-state="readonly"]`,
		".cell-label",
		".status:focus",
	} {
		if !strings.Contains(css, required) {
			t.Errorf("style.css is missing %q", required)
		}
	}
	if strings.Contains(css, "@import") || strings.Contains(css, "url(") {
		t.Error("style.css should not load external resources")
	}
	if strings.Contains(css, "attr(data-label)") {
		t.Error("mobile table labels must be real DOM text, not only CSS data-label content")
	}
}
