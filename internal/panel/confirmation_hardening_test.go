package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
)

func confirmationTestConfig(admissionURL, dir string) Config {
	return Config{
		AdmissionURL:      admissionURL,
		Token:             testBearer,
		Timeout:           2 * time.Second,
		OperationsLogPath: filepath.Join(dir, "operations.jsonl"),
		ConfirmationFile:  filepath.Join(dir, "confirmations.json"),
		AlertOutboxPath:   filepath.Join(dir, "outbox.json"),
	}
}

func TestConfirmationAuthModeValidation(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	config := confirmationTestConfig(admission.server.URL, dir)
	t.Run("default requires rbac", func(t *testing.T) {
		if _, err := New(config); err == nil || !strings.Contains(err.Error(), "-rbac-file") {
			t.Fatalf("New error = %v, want rbac requirement", err)
		}
	})
	t.Run("invalid mode", func(t *testing.T) {
		bad := config
		bad.ConfirmationAuthMode = "unsafe"
		if _, err := New(bad); err == nil {
			t.Fatal("unsupported auth mode accepted")
		}
	})
	t.Run("loopback-dev without rbac", func(t *testing.T) {
		dev := config
		dev.ConfirmationAuthMode = ConfirmationAuthModeLoopbackDev
		server, err := New(dev)
		if err != nil {
			t.Fatalf("New loopback-dev: %v", err)
		}
		server.CloseIdleConnections()
	})
	t.Run("proxy without rbac", func(t *testing.T) {
		proxy := config
		proxy.ConfirmationAuthMode = ConfirmationAuthModeProxy
		server, err := New(proxy)
		if err != nil {
			t.Fatalf("New proxy: %v", err)
		}
		server.CloseIdleConnections()
	})
	t.Run("loopback-dev rejects rbac combination", func(t *testing.T) {
		dev := config
		dev.ConfirmationAuthMode = ConfirmationAuthModeLoopbackDev
		dev.RBACFile = confirmationRBACFile(t)
		if _, err := New(dev); err == nil {
			t.Fatal("loopback-dev accepted rbac combination")
		}
	})
	t.Run("proxy rejects rbac combination", func(t *testing.T) {
		proxy := config
		proxy.ConfirmationAuthMode = ConfirmationAuthModeProxy
		proxy.RBACFile = confirmationRBACFile(t)
		if _, err := New(proxy); err == nil {
			t.Fatal("proxy accepted rbac combination")
		}
	})
	t.Run("negative rate limits", func(t *testing.T) {
		negative := config
		negative.RBACFile = confirmationRBACFile(t)
		negative.ConfirmationRateLimit = -1
		if _, err := New(negative); err == nil {
			t.Fatal("negative rate limit accepted")
		}
		negative = config
		negative.RBACFile = confirmationRBACFile(t)
		negative.ConfirmationRateWindow = -time.Second
		if _, err := New(negative); err == nil {
			t.Fatal("negative rate window accepted")
		}
	})
}

func createConfirmationWithTTL(t *testing.T, path, alertID, requiredRole string, ttlMillis, nowMillis int64) string {
	t.Helper()
	_, handle, err := notify.CreateConfirmation(path, confirmationTestAlert(alertID), requiredRole, ttlMillis, nowMillis)
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

func previewCSRFToken(t *testing.T, handler http.Handler, handle, username, password string) string {
	t.Helper()
	rec := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle), username, password, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body=%s", rec.Code, rec.Body.String())
	}
	return decodeBody[confirmationPreviewResponse](t, rec).CSRFToken
}

func TestConfirmationRateLimitPerActorAndWindow(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	now := testNowMS
	config := confirmationTestConfig(admission.server.URL, dir)
	config.RBACFile = confirmationRBACFile(t)
	config.ConfirmationRateLimit = 1
	config.ConfirmationRateWindow = time.Second
	config.Now = func() time.Time { return time.UnixMilli(now) }
	server, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.CloseIdleConnections()
	handler := server.Handler()
	handleOne := createConfirmationWithTTL(t, config.ConfirmationFile, "rate-1", "operator", 60_000, now)
	handleTwo := createConfirmationWithTTL(t, config.ConfirmationFile, "rate-2", "operator", 60_000, now)

	badForm := url.Values{"action": {handleOne}, "csrf_token": {"bad"}, "confirmation": {"confirm"}}
	first := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", badForm, nil)
	if first.Code != http.StatusForbidden {
		t.Fatalf("first operator POST = %d, want 403", first.Code)
	}
	second := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", badForm, nil)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second operator POST = %d, want 429; body=%s", second.Code, second.Body.String())
	}
	if second.Header().Get("Retry-After") == "" {
		t.Fatal("rate-limited response is missing Retry-After")
	}
	var errorBody struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &errorBody); err != nil || errorBody.Error != "rate_limited" {
		t.Fatalf("rate-limit error body = %s, err=%v", second.Body.String(), err)
	}
	if records := readConfirmations(t, config.ConfirmationFile); records[0].Status != "pending" {
		t.Fatal("rate-limited request changed confirmation state")
	}
	// Another actor has an independent bucket.
	adminToken := previewCSRFToken(t, handler, handleOne, "admin-user", "admin-pass")
	adminForm := url.Values{"action": {handleOne}, "csrf_token": {adminToken}, "confirmation": {"confirm"}}
	adminPost := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "admin-user", "admin-pass", adminForm, nil)
	if adminPost.Code != http.StatusOK {
		t.Fatalf("admin POST = %d, want 200; body=%s", adminPost.Code, adminPost.Body.String())
	}
	// After the window resets, the operator can continue with a fresh handle.
	now += 1_500
	operatorToken := previewCSRFToken(t, handler, handleTwo, "operator-user", "operator-pass")
	operatorForm := url.Values{"action": {handleTwo}, "csrf_token": {operatorToken}, "confirmation": {"confirm"}}
	operatorPost := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", operatorForm, nil)
	if operatorPost.Code != http.StatusOK {
		t.Fatalf("operator POST after window = %d, want 200; body=%s", operatorPost.Code, operatorPost.Body.String())
	}
	records, err := operations.Read(config.OperationsLogPath)
	if err != nil {
		t.Fatal(err)
	}
	foundRateLimit := false
	for _, record := range records {
		if record.Action == "alert.confirm" && record.Status == "denied" && strings.Contains(record.Error, "too many alert confirmation requests") {
			foundRateLimit = true
		}
	}
	if !foundRateLimit {
		t.Fatalf("rate-limit denial was not audited: %+v", records)
	}
}

func TestConfirmationProxyModeAuthenticatesLoopbackHeaders(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	now := testNowMS
	config := confirmationTestConfig(admission.server.URL, dir)
	config.ConfirmationAuthMode = ConfirmationAuthModeProxy
	config.AccessAuditLogPath = filepath.Join(dir, "access.jsonl")
	config.Now = func() time.Time { return time.UnixMilli(now) }
	server, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.CloseIdleConnections()
	handler := server.Handler()
	handle := createConfirmationWithTTL(t, config.ConfirmationFile, "proxy-1", "operator", 60_000, now)
	target := "/api/alerts/confirmation?action=" + url.QueryEscape(handle)

	proxyRequest := func(method, path, remote, user, role string, values url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		var body *strings.Reader
		if values != nil {
			body = strings.NewReader(values.Encode())
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, body)
		req.RemoteAddr = remote
		if values != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if user != "" {
			req.Header.Set("X-Panel-User", user)
		}
		if role != "" {
			req.Header.Set("X-Panel-Role", role)
		}
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := proxyRequest(http.MethodGet, target, "127.0.0.1:41000", "proxy-operator", "operator", nil); rec.Code != http.StatusOK {
		t.Fatalf("loopback proxy preview = %d %s", rec.Code, rec.Body.String())
	}
	if rec := proxyRequest(http.MethodGet, target, "127.0.0.1:41000", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing proxy headers = %d, want 401", rec.Code)
	}
	if rec := proxyRequest(http.MethodGet, target, "192.0.2.10:41000", "proxy-operator", "operator", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("non-loopback proxy preview = %d, want 401", rec.Code)
	}
	if rec := proxyRequest(http.MethodGet, target, "127.0.0.1:41000", "proxy-operator", "superuser", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid proxy role = %d, want 401", rec.Code)
	}
	if rec := proxyRequest(http.MethodGet, target, "127.0.0.1:41000", "proxy-viewer", "viewer", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("proxy viewer preview = %d, want 403", rec.Code)
	}
	if rec := proxyRequest(http.MethodGet, "/overview", "127.0.0.1:41000", "proxy-operator", "operator", nil); rec.Code != http.StatusOK {
		t.Fatalf("proxy page = %d, want 200", rec.Code)
	}
	if rec := proxyRequest(http.MethodGet, "/overview", "127.0.0.1:41000", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated proxy page = %d, want 401", rec.Code)
	}
	preview := proxyRequest(http.MethodGet, target, "127.0.0.1:41000", "proxy-operator", "operator", nil)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview for confirm = %d", preview.Code)
	}
	token := decodeBody[confirmationPreviewResponse](t, preview).CSRFToken
	form := url.Values{"action": {handle}, "csrf_token": {token}, "confirmation": {"confirm"}}
	confirmed := proxyRequest(http.MethodPost, "/alerts/confirm", "127.0.0.1:41000", "proxy-operator", "operator", form)
	if confirmed.Code != http.StatusOK {
		t.Fatalf("proxy confirm = %d %s", confirmed.Code, confirmed.Body.String())
	}
	// A viewer proxy identity cannot confirm.
	viewerHandle := createConfirmationWithTTL(t, config.ConfirmationFile, "proxy-2", "viewer", 60_000, now)
	viewerPreview := proxyRequest(http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(viewerHandle), "127.0.0.1:41000", "proxy-viewer", "viewer", nil)
	if viewerPreview.Code != http.StatusOK {
		t.Fatalf("viewer preview of viewer-required handle = %d, want 200", viewerPreview.Code)
	}
	viewerToken := decodeBody[confirmationPreviewResponse](t, viewerPreview).CSRFToken
	viewerForm := url.Values{"action": {viewerHandle}, "csrf_token": {viewerToken}, "confirmation": {"confirm"}}
	if rec := proxyRequest(http.MethodPost, "/alerts/confirm", "127.0.0.1:41000", "proxy-viewer", "viewer", viewerForm); rec.Code != http.StatusOK {
		t.Fatalf("viewer proxy confirm = %d %s", rec.Code, rec.Body.String())
	}
	records, err := operations.Read(config.AccessAuditLogPath)
	if err != nil {
		t.Fatal(err)
	}
	sawProxyOperator := false
	for _, record := range records {
		if record.Action == "panel.access" && record.Actor == "proxy-operator" && record.Role == "operator" {
			sawProxyOperator = true
		}
		if strings.Contains(record.Actor, "action=") || strings.Contains(record.Target, "action=") {
			t.Fatal("proxy access audit leaked query parameters")
		}
	}
	if !sawProxyOperator {
		t.Fatalf("proxy identity missing from access audit: %+v", records)
	}
}

func TestConfirmationLoopbackDevModeUsesLegacyOperatorIdentity(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	now := testNowMS
	config := confirmationTestConfig(admission.server.URL, dir)
	config.ConfirmationAuthMode = ConfirmationAuthModeLoopbackDev
	config.Now = func() time.Time { return time.UnixMilli(now) }
	server, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.CloseIdleConnections()
	handler := server.Handler()
	handle := createConfirmationWithTTL(t, config.ConfirmationFile, "dev-1", "operator", 60_000, now)
	preview := serve(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle))
	if preview.Code != http.StatusOK {
		t.Fatalf("loopback-dev preview = %d %s", preview.Code, preview.Body.String())
	}
	token := decodeBody[confirmationPreviewResponse](t, preview).CSRFToken
	form := url.Values{"action": {handle}, "csrf_token": {token}, "confirmation": {"confirm"}}
	req := httptest.NewRequest(http.MethodPost, "/alerts/confirm", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback-dev confirm = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConfirmationExplicitFlowBypassesCooldownAndStaysSingleUse(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	now := testNowMS
	config := confirmationTestConfig(admission.server.URL, dir)
	config.RBACFile = confirmationRBACFile(t)
	config.Now = func() time.Time { return time.UnixMilli(now) }
	suppressor, err := notify.NewAlertSuppressor(filepath.Join(dir, "suppressor.json"), time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	alert := confirmationTestAlert("cooldown-confirm")
	// Simulate an automatic policy observation that starts a cooldown for the
	// same alert scope; explicit confirmation remains its own deliberate path.
	decision, err := suppressor.Evaluate(alert, now)
	if err != nil || !decision.Allowed {
		t.Fatalf("policy observation = %+v, %v", decision, err)
	}
	server, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.CloseIdleConnections()
	handler := server.Handler()
	handle := createConfirmationWithTTL(t, config.ConfirmationFile, alert.ID, "operator", 60_000, now)
	token := previewCSRFToken(t, handler, handle, "operator-user", "operator-pass")
	form := url.Values{"action": {handle}, "csrf_token": {token}, "confirmation": {"confirm"}}
	first := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", form, nil)
	if first.Code != http.StatusOK {
		t.Fatalf("explicit confirm = %d %s", first.Code, first.Body.String())
	}
	second := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", form, nil)
	if second.Code != http.StatusConflict {
		t.Fatalf("replay confirm = %d, want 409", second.Code)
	}
	// Verify no secret leaked into the outbox and a single message exists.
	rawOutbox, err := os.ReadFile(config.AlertOutboxPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawOutbox), "topsecret-value") {
		t.Fatal("outbox leaked alert detail secret")
	}
	var outboxFile struct {
		Messages []notify.Message `json:"messages"`
	}
	if err := json.Unmarshal(rawOutbox, &outboxFile); err != nil {
		t.Fatal(err)
	}
	if len(outboxFile.Messages) != 1 {
		t.Fatalf("outbox messages = %d, want 1", len(outboxFile.Messages))
	}
}
