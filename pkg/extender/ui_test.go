package extender

import (
	"crypto/tls"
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
				"X-Content-Type-Options":       "nosniff",
				"X-Frame-Options":              "DENY",
				"Referrer-Policy":              "no-referrer",
				"Cache-Control":                "no-store",
				"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
				"Cross-Origin-Resource-Policy": "same-origin",
			} {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
			if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
				t.Errorf("plain HTTP %s HSTS = %q, want empty", asset.path, got)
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
		`id="overview-instance"`, `id="overview-persistence"`,
		`id="settings-readonly"`, `id="settings-readonly-note"`, `id="audit-card"`,
		`id="config-stale"`, `id="config-stale-text"`, `id="reload-stale"`,
		`id="enabled-help"`, `id="enabled-strict-note"`,
		`id="max_age-help"`, `id="max_age-strict-note"`,
		`id="flow-freshness-block"`, `id="flow-freshness"`,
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
		`id="config-stale"`,
		`role="status"`,
		`id="reload-stale"`,
		`id="enabled-strict-note"`,
		`id="max_age-strict-note"`,
		`id="flow-freshness-block"`,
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
		"capabilities", "require_freshness", "can_disable_gate", "can_zero_max_age",
		"applyCapabilities", "resetCapabilities", "strict-note",
		"overviewGeneration", "configGeneration", "flowGeneration",
		"beginOverviewRequest", "requestOverview", "configWriteController",
		"staleServerRevision", "config-stale", "reload-stale", "updateStaleState",
		"overviewInstance", "overviewPersistence", "started_at", "version",
		"source_freshness", "flowFreshness", "flowFreshnessBlock", "flowColumns",
		"MAX_FLOW_TIMESTAMP_MS", "Number.isNaN", "makeLabeledCell",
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
		".strict-note",
		".stale-notice",
		".freshness-list",
		"thead { display: none; }",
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

func TestAdminSecurityHeadersHSTSOnlyOverTLS(t *testing.T) {
	h := newTestHandler()
	mux := h.AdminMux("secret")

	plain := httptest.NewRecorder()
	mux.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, "/ui", nil))
	if got := plain.Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("plain HTTP HSTS = %q, want empty", got)
	}

	tlsReq := httptest.NewRequest(http.MethodGet, "/ui", nil)
	tlsReq.TLS = &tls.ConnectionState{}
	secure := httptest.NewRecorder()
	mux.ServeHTTP(secure, tlsReq)
	if got := secure.Header().Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Fatalf("TLS HSTS = %q, want max-age=31536000", got)
	}
	if got := secure.Header().Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
		t.Fatalf("TLS CORP = %q, want same-origin", got)
	}
	if got := secure.Header().Get("Permissions-Policy"); !strings.Contains(got, "camera=()") {
		t.Fatalf("TLS Permissions-Policy = %q, want camera=()", got)
	}

	authTLS := httptest.NewRequest(http.MethodGet, "/admin/overview", nil)
	authTLS.TLS = &tls.ConnectionState{}
	authTLS.Header.Set("Authorization", "Bearer wrong")
	unauthorized := httptest.NewRecorder()
	mux.ServeHTTP(unauthorized, authTLS)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized TLS overview status = %d, want 401", unauthorized.Code)
	}
	if got := unauthorized.Header().Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Fatalf("unauthorized TLS overview HSTS = %q, want max-age=31536000", got)
	}
}

func loadUIAssetsForTest(t *testing.T) (string, string, string) {
	t.Helper()
	index, err := uiFS.ReadFile("ui/index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	js, err := uiFS.ReadFile("ui/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	css, err := uiFS.ReadFile("ui/style.css")
	if err != nil {
		t.Fatalf("read style.css: %v", err)
	}
	return string(index), string(js), string(css)
}

func TestUIFlowTimeHandlesInvalidAndOutOfRangeTimestamps(t *testing.T) {
	_, js, _ := loadUIAssetsForTest(t)
	if !strings.Contains(js, "const MAX_FLOW_TIMESTAMP_MS = 8640000000000000;") {
		t.Fatal("app.js is missing the maximum timestamp bound")
	}
	block := regexp.MustCompile(`(?s)function flowTime\(value\) \{.*?\n  \}`).FindString(js)
	if block == "" {
		t.Fatal("app.js is missing flowTime")
	}
	for _, required := range []string{
		"Number.isFinite(ms)",
		"ms <= 0",
		"ms > MAX_FLOW_TIMESTAMP_MS",
		"Number.isNaN(date.getTime())",
		`return "—"`,
		"catch (_error)",
	} {
		if !strings.Contains(block, required) {
			t.Errorf("flowTime is missing %q", required)
		}
	}
	if strings.Contains(block, "new Date(Number(value))") {
		t.Error("flowTime constructs a Date without bounds checks")
	}
	if strings.Contains(block, "toISOString()") {
		t.Error("flowTime should call the guarded formatClockUTC helper")
	}
}

func TestUIRequestGenerationsAbortStaleResponses(t *testing.T) {
	_, js, _ := loadUIAssetsForTest(t)
	beginBlock := regexp.MustCompile(`(?s)function beginOverviewRequest\(externalSignal\) \{.*?\n  \}`).FindString(js)
	if beginBlock == "" || !strings.Contains(beginBlock, "overviewController.abort()") ||
		!strings.Contains(beginBlock, "new AbortController()") ||
		!strings.Contains(beginBlock, "overviewGeneration += 1") {
		t.Fatalf("beginOverviewRequest does not abort and advance the overview generation:\n%s", beginBlock)
	}
	requestBlock := regexp.MustCompile(`(?s)async function requestOverview\(externalSignal\) \{.*?\n  \}`).FindString(js)
	if requestBlock == "" || !strings.Contains(requestBlock, "if (request.generation !== overviewGeneration) return null;") {
		t.Fatalf("requestOverview does not discard stale overview responses:\n%s", requestBlock)
	}
	renderBlock := regexp.MustCompile(`(?s)function renderOverview\(data, generation\) \{.*?\n    renderAccess`).FindString(js)
	if renderBlock == "" || !strings.Contains(renderBlock, "if (generation !== undefined && generation !== overviewGeneration) return;") {
		t.Fatalf("renderOverview does not guard the overview generation:\n%s", renderBlock)
	}
	for _, required := range []string{
		"configGeneration += 1",
		"if (seq !== loadSeq || generation !== configGeneration) return;",
		"if (generation !== configGeneration) return;",
		"if (generation < flowGeneration) return;",
		"flowGeneration = generation;",
		"renderFlow(data.flow, generation)",
		"renderOverview(result.data, result.generation)",
	} {
		if !strings.Contains(js, required) {
			t.Errorf("app.js is missing stale-response guard %q", required)
		}
	}
}

func TestUIStaleRevisionNoticeAndReload(t *testing.T) {
	index, js, _ := loadUIAssetsForTest(t)
	for _, fragment := range []string{`id="config-stale"`, `id="reload-stale"`, `role="status"`, `aria-live="polite"`} {
		if !strings.Contains(index, fragment) {
			t.Errorf("index.html is missing stale notice fragment %q", fragment)
		}
	}
	for _, required := range []string{
		"revision > serverState.revision",
		"setConfigStale(true, revision)",
		"setConfigStale(false, revision)",
		"dom.save.disabled = !connected || !canWrite || locked || !dirty || configStale",
		"if (configStale)",
		"Select Reload before applying",
		`dom.reloadStale.addEventListener("click", reload)`,
	} {
		if !strings.Contains(js, required) {
			t.Errorf("app.js is missing stale revision behavior %q", required)
		}
	}
}

func TestUIFlowRowLabelsForMobileTables(t *testing.T) {
	index, js, css := loadUIAssetsForTest(t)
	if !strings.Contains(css, "thead { display: none; }") {
		t.Fatal("mobile CSS should hide thead")
	}
	if !strings.Contains(css, ".cell-label") || !strings.Contains(css, ".cell-value") {
		t.Fatal("CSS is missing cell label/value styles")
	}
	if strings.Contains(css, "attr(data-label)") {
		t.Fatal("mobile labels must be real DOM text")
	}
	for _, header := range []string{
		"<th scope=\"col\">Card</th>", "<th scope=\"col\">Lease</th>",
		"<th scope=\"col\">Request</th>", "<th scope=\"col\">Event</th>",
	} {
		if !strings.Contains(index, header) {
			t.Errorf("index.html is missing flow header %q", header)
		}
	}
	columns := map[string][]string{
		"cards":         {"Card", "Node", "Slices", "Declared free", "Measured free", "Gap", "Measured", "State"},
		"leases":        {"Lease", "Pod", "Source", "Node / card", "Device", "State", "Window", "Slices", "Memory"},
		"reservations":  {"Request", "Pod", "Claim / lease", "Placement", "Start – end", "Hold", "Lead / wait / gap", "State", "Bound Pod"},
		"notifications": {"Event", "Kind", "State", "Attempts", "Created", "Sent", "Error"},
	}
	for name, labels := range columns {
		line := name + ": [" + strings.Join(quoteAll(labels), ", ") + "]"
		if !strings.Contains(js, line) {
			t.Errorf("app.js flowColumns.%s = %q is missing", name, line)
		}
		call := "appendFlowRow(dom.flow" + strings.ToUpper(name[:1]) + name[1:] + ", flowColumns." + name + ", ["
		if !strings.Contains(js, call) {
			t.Errorf("app.js is missing labelled flow row call %q", call)
		}
		if strings.Contains(js, "appendFlowRow(dom.flow"+strings.ToUpper(name[:1])+name[1:]+", [") {
			t.Errorf("app.js still has an unlabelled flow row call for %s", name)
		}
	}
	appendBlock := regexp.MustCompile(`(?s)function appendFlowRow\(body, labels, values\) \{.*?\n  \}`).FindString(js)
	if appendBlock == "" || !strings.Contains(appendBlock, "makeLabeledCell") {
		t.Fatalf("appendFlowRow must create labelled cells:\n%s", appendBlock)
	}
	cellBlock := regexp.MustCompile(`(?s)function makeLabeledCell\(label, text\) \{.*?\n  \}`).FindString(js)
	if cellBlock == "" || !strings.Contains(cellBlock, `labelSpan.className = "cell-label"`) ||
		!strings.Contains(cellBlock, `valueSpan.className = "cell-value"`) {
		t.Fatalf("makeLabeledCell must emit cell-label and cell-value spans:\n%s", cellBlock)
	}
}

func quoteAll(values []string) []string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = `"` + value + `"`
	}
	return quoted
}

func TestUIStrictCapabilitiesAndInstanceTruth(t *testing.T) {
	_, js, _ := loadUIAssetsForTest(t)
	for _, required := range []string{
		"function normalizeCapabilities(raw)",
		"raw.require_freshness === true",
		"raw.can_disable_gate",
		"raw.can_zero_max_age",
		"capabilities = normalizeCapabilities(data.capabilities)",
		"applyCapabilities()",
		"dom.enabled.disabled = !connected || !canWrite || Boolean(busy) || gateLocked",
		`dom.maxAge.setAttribute("min", capabilities.canZeroMaxAge ? "0" : "1")`,
		"!capabilities.canZeroMaxAge && maxAge.value === 0",
		"Strict freshness requires max sample age greater than 0.",
		"Strict freshness requires the gate to stay enabled on this listener.",
		"formatOverviewInstance(data.version, data.started_at)",
		"formatOverviewPersistence(data.persistence, data.process_local)",
		"data.process_local",
		"source_freshness",
		"dom.flowFreshnessBlock.hidden = false",
		"item.updated_at_millis",
	} {
		if !strings.Contains(js, required) {
			t.Errorf("app.js is missing capability/instance behavior %q", required)
		}
	}
}
