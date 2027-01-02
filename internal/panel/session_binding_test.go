package panel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
)

const (
	testSyntheticWebhook  = "https://open.feishu.cn/open-apis/bot/v2/hook/synthetic-binding-test-token"
	testSyntheticWebhook2 = "https://open.feishu.cn/open-apis/bot/v2/hook/second-synthetic-token"
)

type recordingSender struct {
	calls atomic.Int32
}

func (s *recordingSender) Send(context.Context, notify.Message) error {
	s.calls.Add(1)
	return nil
}

type bindingFixture struct {
	server   *Server
	handler  http.Handler
	dir      string
	now      *int64
	sender   *recordingSender
	webhooks *[]string
}

func newBindingFixture(t *testing.T, mutate func(*Config)) *bindingFixture {
	t.Helper()
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "notify.key")
	if err := os.WriteFile(keyPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := testNowMS
	sender := &recordingSender{}
	var webhooks []string
	cfg := Config{
		AdmissionURL: admission.server.URL,
		Token:        testBearer,
		Timeout:      2 * time.Second,
		RBACFile: writeRBACTestFile(t, map[string]struct{ role, password string }{
			"viewer-user":   {"viewer", "viewer-pass"},
			"operator-user": {"operator", "operator-pass"},
			"admin-user":    {"admin", "admin-pass"},
			"admin-two":     {"admin", "admin-two-pass"},
		}),
		OperationsLogPath:   filepath.Join(dir, "operations.jsonl"),
		ConfirmationFile:    filepath.Join(dir, "confirmations.json"),
		AlertOutboxPath:     filepath.Join(dir, "outbox.json"),
		SessionStorePath:    filepath.Join(dir, "sessions.json"),
		NotifySecretFile:    filepath.Join(dir, "notify-secret.json"),
		NotifySecretKeyFile: keyPath,
		ExternalBaseURL:     "https://panel.example",
		Now:                 func() time.Time { return time.UnixMilli(now) },
		NotifySenderFactory: func(webhookURL string) notify.Sender {
			webhooks = append(webhooks, webhookURL)
			return sender
		},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(server.CloseIdleConnections)
	return &bindingFixture{server: server, handler: server.Handler(), dir: dir, now: &now, sender: sender, webhooks: &webhooks}
}

var (
	csrfMetaPattern = regexp.MustCompile(`<meta name="panel-session-csrf" content="([0-9a-f]{64})">`)
	bindURLPattern  = regexp.MustCompile(`id="binding-url">(https://panel\.example/bind\?code=[0-9a-f]{64})<`)
)

func loginSession(t *testing.T, handler http.Handler, name, password string) (*http.Cookie, string) {
	t.Helper()
	values := url.Values{"name": {name}, "password": {password}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/session/login", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://panel.test")
	req.Host = "panel.test"
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s status = %d body=%s", name, rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login set %d cookies", len(cookies))
	}
	page := httptest.NewRecorder()
	pageReq := httptest.NewRequest(http.MethodGet, "/overview", nil)
	pageReq.AddCookie(cookies[0])
	handler.ServeHTTP(page, pageReq)
	if page.Code != http.StatusOK {
		t.Fatalf("overview with session status = %d", page.Code)
	}
	match := csrfMetaPattern.FindStringSubmatch(page.Body.String())
	if match == nil {
		t.Fatal("session CSRF meta tag missing")
	}
	return cookies[0], match[1]
}

func sessionRequest(t *testing.T, handler http.Handler, method, target string, cookie *http.Cookie, values url.Values, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if values != nil {
		body = strings.NewReader(values.Encode())
	} else {
		body = strings.NewReader("")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, body)
	req.Host = "panel.test"
	if values != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://panel.test")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	handler.ServeHTTP(rec, req)
	return rec
}

func readOperationsRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("bad operations line: %v", err)
		}
		records = append(records, record)
	}
	return records
}

func TestSessionLoginLogoutFlow(t *testing.T) {
	fixture := newBindingFixture(t, nil)
	handler := fixture.handler

	page := sessionRequest(t, handler, http.MethodGet, "/session/login", nil, nil, nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `id="session-login-form"`) {
		t.Fatalf("login page status = %d", page.Code)
	}
	// The public login page must be able to load its assets without credentials.
	script := sessionRequest(t, handler, http.MethodGet, "/static/app.js", nil, nil, nil)
	if script.Code != http.StatusOK || !strings.HasPrefix(script.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(script.Body.String(), "initSessionLogin") {
		t.Fatalf("public app.js status = %d type = %s", script.Code, script.Header().Get("Content-Type"))
	}
	style := sessionRequest(t, handler, http.MethodGet, "/static/style.css", nil, nil, nil)
	if style.Code != http.StatusOK || !strings.HasPrefix(style.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("public style.css status = %d type = %s", style.Code, style.Header().Get("Content-Type"))
	}

	denied := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"wrong-pass"}}, nil)
	if denied.Code != http.StatusUnauthorized || !strings.Contains(denied.Body.String(), "invalid_credentials") {
		t.Fatalf("wrong password status = %d body=%s", denied.Code, denied.Body.String())
	}

	rec := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"admin-pass"}}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) || !strings.Contains(rec.Body.String(), `"next":"/overview"`) {
		t.Fatalf("login status = %d body=%s", rec.Code, rec.Body.String())
	}
	setCookie := rec.Header().Get("Set-Cookie")
	for _, attribute := range []string{"HttpOnly", "SameSite=Strict", "Path=/", "Max-Age=28800", sessionCookieName + "="} {
		if !strings.Contains(setCookie, attribute) {
			t.Fatalf("cookie missing %q: %s", attribute, setCookie)
		}
	}
	if strings.Contains(setCookie, "Secure") {
		t.Fatalf("plain HTTP login must not set Secure: %s", setCookie)
	}

	cookie, csrf := loginSession(t, handler, "admin-user", "admin-pass")
	overview := sessionRequest(t, handler, http.MethodGet, "/overview", cookie, nil, nil)
	if overview.Code != http.StatusOK || !strings.Contains(overview.Body.String(), `href="/bind"`) || !strings.Contains(overview.Body.String(), `id="session-logout"`) {
		t.Fatalf("session overview status = %d", overview.Code)
	}
	if strings.Contains(overview.Header().Get(basicChallengeHeader), "Basic") {
		t.Fatal("session request was challenged for Basic auth")
	}

	viewerCookie, _ := loginSession(t, handler, "viewer-user", "viewer-pass")
	if rec := sessionRequest(t, handler, http.MethodGet, "/bind", viewerCookie, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer bind page status = %d", rec.Code)
	}
	if rec := sessionRequest(t, handler, http.MethodGet, "/api/notify/webhook", viewerCookie, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer binding status code = %d", rec.Code)
	}
	if rec := sessionRequest(t, handler, http.MethodPost, "/session/logout", viewerCookie, url.Values{}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("logout without csrf status = %d", rec.Code)
	}

	if rec := sessionRequest(t, handler, http.MethodPost, "/session/logout", cookie, url.Values{"csrf_token": {strings.Repeat("0", 64)}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("logout with wrong csrf status = %d", rec.Code)
	}
	logout := sessionRequest(t, handler, http.MethodPost, "/session/logout", cookie, url.Values{"csrf_token": {csrf}}, nil)
	if logout.Code != http.StatusOK || !strings.Contains(logout.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("logout status = %d cookie=%s", logout.Code, logout.Header().Get("Set-Cookie"))
	}
	if rec := sessionRequest(t, handler, http.MethodGet, "/overview", cookie, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session overview status = %d", rec.Code)
	}
	if rec := sessionRequest(t, handler, http.MethodGet, "/session/logout", cookie, nil, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET logout status = %d", rec.Code)
	}

	sessionPath := filepath.Join(fixture.dir, "sessions.json")
	info, err := os.Stat(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("session file mode = %v", info.Mode().Perm())
	}
	data, _ := os.ReadFile(sessionPath)
	if strings.Contains(string(data), "admin-pass") || !strings.Contains(string(data), `"version"`) {
		t.Fatalf("session file must hold identifiers only: %s", data)
	}

	records := readOperationsRecords(t, filepath.Join(fixture.dir, "operations.jsonl"))
	var ok, deniedRecords int
	for _, record := range records {
		if record["scope"] != "panel-session" {
			t.Fatalf("unexpected scope %v", record["scope"])
		}
		if errorText, _ := record["error"].(string); strings.Contains(errorText, "admin-pass") {
			t.Fatal("audit record leaked the password")
		}
		switch record["status"] {
		case "ok":
			ok++
		case "denied":
			deniedRecords++
		}
	}
	if ok != 4 || deniedRecords != 3 {
		t.Fatalf("session audit ok=%d denied=%d records=%d", ok, deniedRecords, len(records))
	}
}

func TestSessionRateLimitOriginAndNext(t *testing.T) {
	fixture := newBindingFixture(t, func(cfg *Config) { cfg.LoginRateLimit = 2 })
	handler := fixture.handler

	for attempt := 0; attempt < 2; attempt++ {
		if rec := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"wrong-pass"}}, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", attempt, rec.Code)
		}
	}
	limited := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"admin-pass"}}, nil)
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limited status = %d retry=%q", limited.Code, limited.Header().Get("Retry-After"))
	}
	*fixture.now += int64((2 * time.Minute).Milliseconds())
	if rec := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"nobody"}, "password": {"x"}}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown user status = %d", rec.Code)
	}

	crossOrigin := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"admin-pass"}}, map[string]string{"Origin": "https://evil.example"})
	if crossOrigin.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d", crossOrigin.Code)
	}
	crossSite := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"admin-pass"}}, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if crossSite.Code != http.StatusForbidden {
		t.Fatalf("cross-site status = %d", crossSite.Code)
	}
	for _, next := range []string{"https://evil.example/", "//evil.example", "/bind?code=abc"} {
		rec := sessionRequest(t, handler, http.MethodGet, "/session/login?next="+url.QueryEscape(next), nil, nil, nil)
		want := "/overview"
		if next == "/bind?code=abc" {
			want = next
		}
		if !strings.Contains(rec.Body.String(), `value="`+want+`"`) {
			t.Fatalf("next %q rendered without %q", next, want)
		}
	}
	if rec := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"admin-pass"}, "next": {"https://evil.example"}}, nil); !strings.Contains(rec.Body.String(), `"next":"/overview"`) {
		t.Fatalf("posted next not sanitized: %s", rec.Body.String())
	}
	*fixture.now += int64((2 * time.Minute).Milliseconds())
	if rec := sessionRequest(t, handler, http.MethodPost, "/session/login", nil, url.Values{"name": {"admin-user"}, "password": {"admin-pass"}, "extra": {"x"}}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d", rec.Code)
	}
}

func TestSessionStoreValidationAndRestart(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	base := func() Config {
		return Config{
			AdmissionURL:      admission.server.URL,
			Token:             testBearer,
			Timeout:           time.Second,
			RBACFile:          confirmationRBACFile(t),
			OperationsLogPath: filepath.Join(dir, "operations.jsonl"),
			SessionStorePath:  filepath.Join(dir, "sessions.json"),
			Now:               func() time.Time { return time.UnixMilli(testNowMS) },
		}
	}
	if cfg := base(); cfg.RBACFile == "" {
		t.Fatal("rbac file missing")
	}
	withoutRBAC := base()
	withoutRBAC.RBACFile = ""
	if _, err := New(withoutRBAC); err == nil || !strings.Contains(err.Error(), "-rbac-file") {
		t.Fatalf("sessions without rbac error = %v", err)
	}
	withoutLog := base()
	withoutLog.OperationsLogPath = ""
	if _, err := New(withoutLog); err == nil {
		t.Fatal("sessions without operations log accepted")
	}
	clash := base()
	clash.OperationsLogPath = clash.SessionStorePath
	if _, err := New(clash); err == nil {
		t.Fatal("session path equal to operations log accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(base()); err == nil {
		t.Fatal("unsupported session version accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(base()); err == nil {
		t.Fatal("corrupt session file accepted")
	}
	if err := os.Remove(filepath.Join(dir, "sessions.json")); err != nil {
		t.Fatal(err)
	}

	fixture := newBindingFixture(t, nil)
	cookie, _ := loginSession(t, fixture.handler, "operator-user", "operator-pass")
	*fixture.now += int64((9 * time.Hour).Milliseconds())
	if rec := sessionRequest(t, fixture.handler, http.MethodGet, "/overview", cookie, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired session status = %d", rec.Code)
	}
	fresh, _ := loginSession(t, fixture.handler, "operator-user", "operator-pass")
	restarted, err := newSessionStore(filepath.Join(fixture.dir, "sessions.json"), func() time.Time { return time.UnixMilli(*fixture.now) })
	if err != nil {
		t.Fatalf("reload session store: %v", err)
	}
	if _, ok := restarted.lookup(fresh.Value); !ok {
		t.Fatal("live session did not survive a restart")
	}
	if _, ok := restarted.lookup(cookie.Value); ok {
		t.Fatal("expired session survived a restart")
	}
}

func TestNotifyBindingDirectFlow(t *testing.T) {
	fixture := newBindingFixture(t, nil)
	handler := fixture.handler
	cookie, csrf := loginSession(t, handler, "admin-user", "admin-pass")

	bindPage := sessionRequest(t, handler, http.MethodGet, "/bind", cookie, nil, nil)
	body := bindPage.Body.String()
	if bindPage.Code != http.StatusOK || !strings.Contains(body, `id="binding-qr-image"`) || !strings.Contains(body, `<svg`) {
		t.Fatalf("bind page status = %d", bindPage.Code)
	}
	match := bindURLPattern.FindStringSubmatch(body)
	if match == nil {
		t.Fatal("bind URL with one-time code missing")
	}

	for _, invalid := range []string{"http://open.feishu.cn/open-apis/bot/v2/hook/x", "https://evil.example/hook", "https://open.feishu.cn/open-apis/bot/v2/hook/x?token=1", "ftp://open.feishu.cn/x", "https://127.0.0.1/hook"} {
		rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"csrf_token": {csrf}, "webhook": {invalid}}, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_webhook") {
			t.Fatalf("invalid webhook %q status = %d", invalid, rec.Code)
		}
	}
	if len(*fixture.webhooks) != 0 {
		t.Fatal("invalid webhooks reached the sender factory")
	}
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"csrf_token": {"wrong"}, "webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong csrf status = %d", rec.Code)
	}
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"csrf_token": {csrf}, "code": {strings.Repeat("a", 64)}, "webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("both code and csrf status = %d", rec.Code)
	}
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"csrf_token": {csrf}, "webhook": {testSyntheticWebhook}}, map[string]string{"Origin": "https://evil.example"}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin bind status = %d", rec.Code)
	}

	bound := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"csrf_token": {csrf}, "webhook": {testSyntheticWebhook}}, nil)
	if bound.Code != http.StatusOK || !strings.Contains(bound.Body.String(), `"status":"bound"`) || !strings.Contains(bound.Body.String(), `"delivery_active":true`) {
		t.Fatalf("bind status = %d body=%s", bound.Code, bound.Body.String())
	}
	if strings.Contains(bound.Body.String(), "synthetic-binding-test-token") {
		t.Fatal("bind response echoed the webhook")
	}
	if len(*fixture.webhooks) != 1 || (*fixture.webhooks)[0] != testSyntheticWebhook {
		t.Fatalf("sender factory calls = %v", *fixture.webhooks)
	}

	storePath := filepath.Join(fixture.dir, "notify-secret.json")
	info, err := os.Stat(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("secret file mode = %v", info.Mode().Perm())
	}
	stored, _ := os.ReadFile(storePath)
	var record map[string]any
	if err := json.Unmarshal(stored, &record); err != nil || record["version"] != float64(1) || record["ciphertext"] == "" || record["nonce"] == "" {
		t.Fatalf("secret record = %s err=%v", stored, err)
	}
	if strings.Contains(string(stored), "synthetic-binding-test-token") || strings.Contains(string(stored), "open.feishu.cn") {
		t.Fatal("secret file holds the webhook in clear text")
	}

	status := sessionRequest(t, handler, http.MethodGet, "/api/notify/webhook", cookie, nil, nil)
	if status.Code != http.StatusOK || strings.Contains(status.Body.String(), "synthetic-binding-test-token") || !strings.Contains(status.Body.String(), `"bound":true`) {
		t.Fatalf("status body = %s", status.Body.String())
	}
	var statusRecord map[string]any
	_ = json.Unmarshal(status.Body.Bytes(), &statusRecord)
	fingerprint, _ := statusRecord["fingerprint"].(string)
	if len(fingerprint) != 8 {
		t.Fatalf("fingerprint = %q", fingerprint)
	}
	afterPage := sessionRequest(t, handler, http.MethodGet, "/bind", cookie, nil, nil)
	if strings.Contains(afterPage.Body.String(), "synthetic-binding-test-token") || !strings.Contains(afterPage.Body.String(), fingerprint) {
		t.Fatal("bind page after binding must show the fingerprint and never the value")
	}

	operatorCookie, _ := loginSession(t, handler, "operator-user", "operator-pass")
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", operatorCookie, url.Values{"csrf_token": {csrf}, "webhook": {testSyntheticWebhook2}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("operator bind status = %d", rec.Code)
	}
	basicRequest := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/notify/webhook", strings.NewReader(url.Values{"csrf_token": {csrf}, "webhook": {testSyntheticWebhook2}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth("admin-user", "admin-pass")
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := basicRequest(); rec.Code != http.StatusForbidden {
		t.Fatalf("Basic auth direct bind status = %d", rec.Code)
	}
	if len(*fixture.webhooks) != 1 {
		t.Fatalf("rejected binds reached the sender factory: %v", *fixture.webhooks)
	}

	for _, auditRecord := range readOperationsRecords(t, filepath.Join(fixture.dir, "operations.jsonl")) {
		if auditRecord["scope"] == "notify-binding" {
			encoded, _ := json.Marshal(auditRecord)
			if strings.Contains(string(encoded), "synthetic") || strings.Contains(string(encoded), "open.feishu.cn") {
				t.Fatalf("binding audit leaked the webhook: %s", encoded)
			}
		}
	}
	if rec := sessionRequest(t, handler, http.MethodGet, "/notify/webhook", cookie, nil, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET binding route status = %d", rec.Code)
	}
}

func TestNotifyBindingCodeFlow(t *testing.T) {
	fixture := newBindingFixture(t, func(cfg *Config) { cfg.BindRateLimit = 1 })
	handler := fixture.handler
	desktopCookie, _ := loginSession(t, handler, "admin-user", "admin-pass")
	page := sessionRequest(t, handler, http.MethodGet, "/bind", desktopCookie, nil, nil)
	match := bindURLPattern.FindStringSubmatch(page.Body.String())
	if match == nil {
		t.Fatal("bind URL missing")
	}
	code := strings.TrimPrefix(match[1], "https://panel.example/bind?code=")

	phoneCookie, _ := loginSession(t, handler, "admin-user", "admin-pass")
	phonePage := sessionRequest(t, handler, http.MethodGet, "/bind?code="+code, phoneCookie, nil, nil)
	if phonePage.Code != http.StatusOK || !strings.Contains(phonePage.Body.String(), `id="binding-phone-form"`) || strings.Contains(phonePage.Body.String(), `id="binding-qr-image"`) {
		t.Fatalf("phone page status = %d", phonePage.Code)
	}
	// An existing session never receives a request value in a Location header:
	// a valid bind target is served directly and anything else goes to /overview.
	loginWithBind := sessionRequest(t, handler, http.MethodGet, "/session/login?next="+url.QueryEscape("/bind?code="+code), phoneCookie, nil, nil)
	if loginWithBind.Code != http.StatusOK || loginWithBind.Header().Get("Location") != "" || !strings.Contains(loginWithBind.Body.String(), `id="binding-phone-form"`) {
		t.Fatalf("existing session with a bind target status = %d location = %q", loginWithBind.Code, loginWithBind.Header().Get("Location"))
	}
	loginWithForeignNext := sessionRequest(t, handler, http.MethodGet, "/session/login?next="+url.QueryEscape("https://evil.example/"), phoneCookie, nil, nil)
	if loginWithForeignNext.Code != http.StatusSeeOther || loginWithForeignNext.Header().Get("Location") != "/overview" {
		t.Fatalf("existing session with a foreign next status = %d location = %q", loginWithForeignNext.Code, loginWithForeignNext.Header().Get("Location"))
	}
	otherCookie, _ := loginSession(t, handler, "admin-two", "admin-two-pass")
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", otherCookie, url.Values{"code": {code}, "webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("another admin user redeeming status = %d", rec.Code)
	}
	// A rejected redemption burns the code so it cannot be tried again.
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", desktopCookie, url.Values{"code": {code}, "webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "invalid_binding_code") {
		t.Fatalf("burned code status = %d body=%s", rec.Code, rec.Body.String())
	}
	*fixture.now += int64((2 * time.Minute).Milliseconds())

	expiredPage := sessionRequest(t, handler, http.MethodGet, "/bind", desktopCookie, nil, nil)
	expiredMatch := bindURLPattern.FindStringSubmatch(expiredPage.Body.String())
	if expiredMatch == nil {
		t.Fatal("second bind URL missing")
	}
	expiredCode := strings.TrimPrefix(expiredMatch[1], "https://panel.example/bind?code=")
	*fixture.now += int64((61 * time.Second).Milliseconds())
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", phoneCookie, url.Values{"code": {expiredCode}, "webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expired code status = %d", rec.Code)
	}

	*fixture.now += int64(time.Minute.Milliseconds())
	livePage := sessionRequest(t, handler, http.MethodGet, "/bind", desktopCookie, nil, nil)
	liveMatch := bindURLPattern.FindStringSubmatch(livePage.Body.String())
	if liveMatch == nil {
		t.Fatal("third bind URL missing")
	}
	liveCode := strings.TrimPrefix(liveMatch[1], "https://panel.example/bind?code=")
	bound := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", phoneCookie, url.Values{"code": {liveCode}, "webhook": {testSyntheticWebhook}}, nil)
	if bound.Code != http.StatusOK || len(*fixture.webhooks) != 1 {
		t.Fatalf("phone redeem status = %d factory calls = %v", bound.Code, *fixture.webhooks)
	}
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", phoneCookie, url.Values{"code": {liveCode}, "webhook": {testSyntheticWebhook2}}, nil); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("binding rate limit status = %d", rec.Code)
	}
	*fixture.now += int64((2 * time.Minute).Milliseconds())
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", phoneCookie, url.Values{"code": {liveCode}, "webhook": {testSyntheticWebhook2}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("replayed code status = %d", rec.Code)
	}
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", nil, url.Values{"code": {liveCode}, "webhook": {testSyntheticWebhook2}}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous redeem status = %d", rec.Code)
	}
}

func TestNotifyBindingDisabledAndStartup(t *testing.T) {
	withoutKey := newBindingFixture(t, func(cfg *Config) {
		cfg.NotifySecretKeyFile = ""
		cfg.ExternalBaseURL = ""
	})
	cookie, _ := loginSession(t, withoutKey.handler, "admin-user", "admin-pass")
	page := sessionRequest(t, withoutKey.handler, http.MethodGet, "/bind", cookie, nil, nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Binding is disabled") {
		t.Fatalf("disabled bind page status = %d", page.Code)
	}
	if rec := sessionRequest(t, withoutKey.handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled bind status = %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(withoutKey.dir, "notify-secret.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("disabled binding wrote a store")
	}

	keyDir := t.TempDir()
	writeKey := func(name, content string) string {
		path := filepath.Join(keyDir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, err := loadNotifySecretKey("relative.key"); err == nil {
		t.Fatal("relative key path accepted")
	}
	if _, err := loadNotifySecretKey(filepath.Join(keyDir, "missing")); err == nil {
		t.Fatal("missing key file accepted")
	}
	if _, err := loadNotifySecretKey(keyDir); err == nil {
		t.Fatal("directory key accepted")
	}
	if _, err := loadNotifySecretKey(writeKey("short", "0123456789abcdef")); err == nil {
		t.Fatal("short key accepted")
	}
	if _, err := loadNotifySecretKey(writeKey("text", "not-key-material-that-is-long-enough")); err == nil {
		t.Fatal("malformed key accepted")
	}
	rawKey, err := loadNotifySecretKey(writeKey("raw", "0123456789abcdef0123456789abcdef"))
	if err != nil || string(rawKey) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("raw key = %v %v", rawKey, err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	if encodedKey, err := loadNotifySecretKey(writeKey("b64", encoded+"\n")); err != nil || string(encodedKey) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("base64 key = %v %v", encodedKey, err)
	}

	fixture := newBindingFixture(t, nil)
	cookie, csrf := loginSession(t, fixture.handler, "admin-user", "admin-pass")
	if rec := sessionRequest(t, fixture.handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"csrf_token": {csrf}, "webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind status = %d", rec.Code)
	}
	restart := func(keyContent string) ([]string, error) {
		admission := newFakeAdmission(t, standardHandlers(testBearer))
		var rebuilt []string
		_, err := New(Config{
			AdmissionURL:        admission.server.URL,
			Token:               testBearer,
			Timeout:             time.Second,
			RBACFile:            confirmationRBACFile(t),
			OperationsLogPath:   filepath.Join(fixture.dir, "operations-restart.jsonl"),
			ConfirmationFile:    filepath.Join(fixture.dir, "confirmations-restart.json"),
			AlertOutboxPath:     filepath.Join(fixture.dir, "outbox-restart.json"),
			NotifySecretFile:    filepath.Join(fixture.dir, "notify-secret.json"),
			NotifySecretKeyFile: writeKey("restart-"+keyContent[:4], keyContent),
			Now:                 func() time.Time { return time.UnixMilli(testNowMS) },
			NotifySenderFactory: func(webhookURL string) notify.Sender {
				rebuilt = append(rebuilt, webhookURL)
				return &recordingSender{}
			},
		})
		return rebuilt, err
	}
	rebuilt, err := restart("0123456789abcdef0123456789abcdef")
	if err != nil || len(rebuilt) != 1 || rebuilt[0] != testSyntheticWebhook {
		t.Fatalf("restart with the right key rebuilt=%v err=%v", rebuilt, err)
	}
	if _, err := restart("99999999999999999999999999999999"); err == nil {
		t.Fatal("restart with a wrong key accepted")
	}
	storePath := filepath.Join(fixture.dir, "notify-secret.json")
	tampered, _ := os.ReadFile(storePath)
	var tamperedRecord map[string]any
	_ = json.Unmarshal(tampered, &tamperedRecord)
	tamperedRecord["ciphertext"] = "AAAA"
	tamperedBytes, _ := json.Marshal(tamperedRecord)
	if err := os.WriteFile(storePath, tamperedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := restart("0123456789abcdef0123456789abcdef"); err == nil {
		t.Fatal("tampered store accepted")
	}
}

func TestNotifyBindingDeliversAfterBind(t *testing.T) {
	fixture := newBindingFixture(t, nil)
	handler := fixture.handler
	now := fixture.now
	cookie, csrf := loginSession(t, handler, "admin-user", "admin-pass")
	if rec := sessionRequest(t, handler, http.MethodPost, "/notify/webhook", cookie, url.Values{"csrf_token": {csrf}, "webhook": {testSyntheticWebhook}}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind status = %d", rec.Code)
	}
	if !fixture.server.binding.status().DeliveryActive {
		t.Fatal("delivery not active after bind")
	}
	confirmationPath := filepath.Join(fixture.dir, "confirmations.json")
	_, handle, err := notify.CreateConfirmation(confirmationPath, confirmationTestAlert("alert-bound-1"), "operator", 60_000, *now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := notify.ConfirmAlert(confirmationPath, handle, "admin-user", "admin", *now, fixture.server.alertOutbox); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if delivered, failed, err := fixture.server.alertOutbox.FlushSafe(context.Background()); err != nil || delivered != 1 || failed != 0 {
		t.Fatalf("flush delivered=%d failed=%d err=%v", delivered, failed, err)
	}
	if fixture.sender.calls.Load() != 1 {
		t.Fatalf("sender calls = %d", fixture.sender.calls.Load())
	}
	for _, message := range fixture.server.alertOutbox.Messages() {
		if message.State != "sent" || strings.Contains(message.LastError, "synthetic") {
			t.Fatalf("message = %+v", message)
		}
	}
}
