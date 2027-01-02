package cli

import (
	"bytes"
	"context"
	"io"
	"net"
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

type lockedBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

func TestPanelFlagValidation(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantText string
	}{
		{name: "missing admission url", args: []string{"panel"}, wantText: "-admission-url is required"},
		{name: "unsupported scheme", args: []string{"panel", "-admission-url", "ftp://127.0.0.1:8080"}, wantText: "http or https"},
		{name: "query in admission url", args: []string{"panel", "-admission-url", "http://127.0.0.1:8080?x=1"}, wantText: "query"},
		{name: "non-positive timeout", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-timeout", "0s"}, wantText: "-timeout must be > 0"},
		{name: "negative timeout", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-timeout", "-1s"}, wantText: "-timeout must be > 0"},
		{name: "invalid listen", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-listen", "127.0.0.1"}, wantText: "invalid -listen"},
		{name: "empty listen", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-listen", " "}, wantText: "-listen"},
		{name: "ca without https", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-ca", "ca.pem"}, wantText: "-ca requires an https"},
		{name: "component without equals", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-component", "nodivider"}, wantText: "want name=url"},
		{name: "component bad scheme", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-component", "worker=ftp://127.0.0.1:2"}, wantText: "http or https"},
		{name: "component bad name", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-component", "bad name=http://127.0.0.1:2"}, wantText: "component name"},
		{name: "duplicate component", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-component", "worker=http://127.0.0.1:2", "-component", "worker=http://127.0.0.1:3"}, wantText: "duplicate -component"},
		{name: "token flag rejected", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-token", "secretvalue"}, wantText: "flag provided but not defined"},
		{name: "invalid confirmation auth mode", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-confirmation-auth-mode", "bogus"}, wantText: "-confirmation-auth-mode must be rbac, loopback-dev, or proxy"},
		{name: "zero confirmation rate limit", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-confirm-rate-limit", "0"}, wantText: "-confirm-rate-limit must be > 0"},
		{name: "negative confirmation rate limit", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-confirm-rate-limit", "-1"}, wantText: "-confirm-rate-limit must be > 0"},
		{name: "zero confirmation rate window", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "-confirm-rate-window", "0s"}, wantText: "-confirm-rate-window must be > 0"},
		{name: "unexpected argument", args: []string{"panel", "-admission-url", "http://127.0.0.1:1", "extra"}, wantText: "unexpected argument"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(tc.args, &stdout, &stderr)
			if code != 2 {
				t.Fatalf("code = %d, want 2; stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantText)
			}
			if strings.Contains(stderr.String(), "secretvalue") {
				t.Fatalf("stderr echoed a rejected token flag value: %q", stderr.String())
			}
		})
	}
}

func TestPanelHelpAndUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("help code = %d", code)
	}
	if !strings.Contains(stdout.String(), "panel") {
		t.Fatalf("usage does not list panel: %s", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"panel", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("panel -h code = %d, stderr = %s", code, stderr.String())
	}
	for _, flagName := range []string{"-listen", "-admission-url", "-token-env", "-token-file", "-ca", "-component", "-timeout", "-rbac-file", "-operations-log", "-access-audit-log", "-confirmation-file", "-alert-outbox", "-confirmation-auth-mode", "-confirm-rate-limit", "-confirm-rate-window"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Errorf("panel -h is missing %s: %s", flagName, stderr.String())
		}
	}
}

func TestPanelConfirmationConfigFailsClosed(t *testing.T) {
	dir := t.TempDir()
	confirmation := filepath.Join(dir, "confirmations.json")
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"panel", "-admission-url", "http://127.0.0.1:1",
		"-confirmation-file", confirmation,
	}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "requires -confirmation-file, -alert-outbox, and -operations-log") {
		t.Fatalf("partial confirmation config code=%d stderr=%q", code, stderr.String())
	}
}

func TestPanelConfirmationRequiresRBACByDefault(t *testing.T) {
	dir := t.TempDir()
	args := []string{
		"-listen", "127.0.0.1:0",
		"-admission-url", "http://127.0.0.1:1",
		"-confirmation-file", filepath.Join(dir, "confirmations.json"),
		"-alert-outbox", filepath.Join(dir, "outbox.json"),
		"-operations-log", filepath.Join(dir, "operations.jsonl"),
	}
	var stderr lockedBuffer
	if code := runPanelContext(context.Background(), args, &stderr); code != 1 {
		t.Fatalf("code = %d, want 1; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "requires -rbac-file") {
		t.Fatalf("stderr = %q, want rbac requirement", stderr.String())
	}
	nonLoopback := append(append([]string(nil), args...), "-listen", "0.0.0.0:0", "-confirmation-auth-mode", "loopback-dev")
	stderr = lockedBuffer{}
	if code := runPanelContext(context.Background(), nonLoopback, &stderr); code != 2 {
		t.Fatalf("non-loopback loopback-dev code = %d, want 2; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "requires a loopback -listen address") {
		t.Fatalf("stderr = %q, want loopback requirement", stderr.String())
	}
	proxyNonLoopback := append(append([]string(nil), args...), "-listen", ":0", "-confirmation-auth-mode", "proxy")
	stderr = lockedBuffer{}
	if code := runPanelContext(context.Background(), proxyNonLoopback, &stderr); code != 2 {
		t.Fatalf("non-loopback proxy code = %d, want 2; stderr = %s", code, stderr.String())
	}
}

func TestPanelSessionAndBindingFlagValidation(t *testing.T) {
	t.Setenv("PANEL_SECRET_KEY_FILE", "")
	dir := t.TempDir()
	operations := filepath.Join(dir, "operations.jsonl")
	base := []string{"-listen", "127.0.0.1:0", "-admission-url", "http://127.0.0.1:1"}
	cases := []struct {
		name  string
		extra []string
		code  int
		want  string
	}{
		{"external base without secret file", []string{"-external-base-url", "https://panel.example"}, 2, "-external-base-url requires -notify-secret-file"},
		{"zero login rate window", []string{"-login-rate-window", "0s"}, 2, "-login-rate-limit and -login-rate-window"},
		{"zero bind rate limit", []string{"-bind-rate-limit", "0"}, 2, "-bind-rate-limit and -bind-rate-window"},
		{"session file without rbac", []string{"-session-file", filepath.Join(dir, "sessions.json"), "-operations-log", operations}, 1, "sessions require -rbac-file"},
		{"notify secret without confirmation", []string{"-notify-secret-file", filepath.Join(dir, "notify.json"), "-operations-log", operations}, 1, "webhook binding requires -confirmation-file"},
		{"notify secret with invalid external base", []string{
			"-notify-secret-file", filepath.Join(dir, "notify.json"), "-operations-log", operations,
			"-confirmation-file", filepath.Join(dir, "confirmations.json"), "-alert-outbox", filepath.Join(dir, "outbox.json"),
			"-confirmation-auth-mode", "loopback-dev", "-external-base-url", "ftp://panel.example",
		}, 1, "external base URL"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var stderr lockedBuffer
			args := append(append([]string(nil), base...), testCase.extra...)
			if code := runPanelContext(context.Background(), args, &stderr); code != testCase.code {
				t.Fatalf("code = %d, want %d; stderr = %s", code, testCase.code, stderr.String())
			}
			if !strings.Contains(stderr.String(), testCase.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), testCase.want)
			}
		})
	}
}

func TestLoadPanelToken(t *testing.T) {
	t.Run("file takes precedence", func(t *testing.T) {
		t.Setenv("PANEL_TEST_TOKEN", "env-credential-1111")
		path := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(path, []byte("file-credential-2222\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := loadPanelToken(path, "PANEL_TEST_TOKEN")
		if err != nil {
			t.Fatalf("loadPanelToken: %v", err)
		}
		if got != "file-credential-2222" {
			t.Fatalf("token = %q, want file credential", got)
		}
	})

	t.Run("environment fallback", func(t *testing.T) {
		t.Setenv("PANEL_TEST_TOKEN", "  env-credential-3333  ")
		got, err := loadPanelToken("", "PANEL_TEST_TOKEN")
		if err != nil {
			t.Fatalf("loadPanelToken: %v", err)
		}
		if got != "env-credential-3333" {
			t.Fatalf("token = %q, want trimmed environment credential", got)
		}
	})

	t.Run("unset token is allowed", func(t *testing.T) {
		got, err := loadPanelToken("", "")
		if err != nil || got != "" {
			t.Fatalf("loadPanelToken = %q, %v; want empty", got, err)
		}
		got, err = loadPanelToken("", "PANEL_TOKEN_NOT_SET_FOR_TEST")
		if err != nil || got != "" {
			t.Fatalf("unset env loadPanelToken = %q, %v; want empty", got, err)
		}
	})

	t.Run("errors do not echo content", func(t *testing.T) {
		dir := t.TempDir()
		missing := filepath.Join(dir, "missing")
		if _, err := loadPanelToken(missing, ""); err == nil || !strings.Contains(err.Error(), "read -token-file") {
			t.Fatalf("missing file error = %v", err)
		}
		empty := filepath.Join(dir, "empty")
		if err := os.WriteFile(empty, []byte(" \n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadPanelToken(empty, ""); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("empty file error = %v", err)
		}
		multi := filepath.Join(dir, "multi")
		if err := os.WriteFile(multi, []byte("first-line\nsecond-line\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadPanelToken(multi, "")
		if err == nil || !strings.Contains(err.Error(), "control character") {
			t.Fatalf("multiline file error = %v", err)
		}
		if strings.Contains(err.Error(), "first-line") || strings.Contains(err.Error(), "second-line") {
			t.Fatalf("error echoed token content: %v", err)
		}
	})
}

type panelMockRequest struct {
	method string
	path   string
	auth   string
}

type panelMock struct {
	mu       sync.Mutex
	requests []panelMockRequest
	server   *httptest.Server
}

func newPanelMock(t *testing.T) *panelMock {
	t.Helper()
	mock := &panelMock{}
	mock.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mock.mu.Lock()
		mock.requests = append(mock.requests, panelMockRequest{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")})
		mock.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/status":
			_, _ = io.WriteString(w, `{"epoch":1,"revision":1,"leases":[]}`)
		case "/cards":
			_, _ = io.WriteString(w, `{"cards":[]}`)
		case "/events":
			_, _ = io.WriteString(w, `{"events":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mock.server.Close)
	return mock
}

func (m *panelMock) recorded() []panelMockRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]panelMockRequest(nil), m.requests...)
}

func waitForPanelAddress(t *testing.T, logs *lockedBuffer, done <-chan int) string {
	t.Helper()
	pattern := regexp.MustCompile(`panel: listening on (127\.0\.0\.1:\d+)`)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case code := <-done:
			t.Fatalf("panel exited early with code %d; logs: %s", code, logs.String())
		default:
		}
		if match := pattern.FindStringSubmatch(logs.String()); len(match) == 2 {
			return match[1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("panel did not report its listen address; logs: %s", logs.String())
	return ""
}

func TestRunPanelServesReadOnlyPagesWithoutTokenLeak(t *testing.T) {
	mock := newPanelMock(t)
	t.Setenv("PANEL_TEST_TOKEN", "env-credential-9c1f")
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "reader-token")
	if err := os.WriteFile(tokenPath, []byte("file-credential-8f2a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logs := &lockedBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- runPanelContext(ctx, []string{
			"-listen", "127.0.0.1:0",
			"-admission-url", mock.server.URL,
			"-token-file", tokenPath,
			"-token-env", "PANEL_TEST_TOKEN",
			"-component", "admission=" + mock.server.URL,
			"-timeout", "2s",
		}, logs)
	}()
	address := waitForPanelAddress(t, logs, done)
	client := &http.Client{Timeout: 3 * time.Second}

	response, err := client.Get("http://" + address + "/overview")
	if err != nil {
		t.Fatalf("GET /overview: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "<title>Overview · Read-only panel</title>") {
		t.Fatalf("GET /overview = %d %s", response.StatusCode, body)
	}

	for _, path := range []string{"/api/overview", "/api/components"} {
		response, err := client.Get("http://" + address + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, response.StatusCode, body)
		}
		if strings.Contains(string(body), "file-credential-8f2a") || strings.Contains(string(body), "env-credential-9c1f") {
			t.Fatalf("GET %s leaked a credential in the response", path)
		}
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("panel exit code = %d; logs = %s", code, logs.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("panel did not shut down after cancellation")
	}
	logText := logs.String()
	if !strings.Contains(logText, "panel: listening on 127.0.0.1:") {
		t.Fatalf("startup log missing listen address: %s", logText)
	}
	if strings.Contains(logText, "file-credential-8f2a") || strings.Contains(logText, "env-credential-9c1f") {
		t.Fatalf("logs leaked a credential: %s", logText)
	}
	sawFileCredential := false
	sawEnvCredential := false
	sawUnauthenticatedReadyz := false
	for _, request := range mock.recorded() {
		if request.method != http.MethodGet {
			t.Errorf("mock saw %s %s, want GET only", request.method, request.path)
		}
		if request.auth == "Bearer file-credential-8f2a" {
			sawFileCredential = true
		}
		if strings.Contains(request.auth, "env-credential-9c1f") {
			sawEnvCredential = true
		}
		if request.path == "/readyz" && request.auth == "" {
			sawUnauthenticatedReadyz = true
		}
	}
	if !sawFileCredential {
		t.Fatal("panel did not use the token file credential")
	}
	if sawEnvCredential {
		t.Fatal("panel used the environment credential even though -token-file was set")
	}
	if !sawUnauthenticatedReadyz {
		t.Fatal("component readiness probe sent no request or sent credentials")
	}
}

func TestRunPanelTokenAndCAErrors(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty-token")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	multi := filepath.Join(dir, "multi-token")
	if err := os.WriteFile(multi, []byte("first-line\nsecond-line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	badCA := filepath.Join(dir, "bad-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingCA := filepath.Join(dir, "missing-ca.pem")
	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantText string
		forbid   string
	}{
		{name: "missing token file", args: []string{"-admission-url", "http://127.0.0.1:1", "-token-file", filepath.Join(dir, "missing-token")}, wantCode: 1, wantText: "read -token-file"},
		{name: "empty token file", args: []string{"-admission-url", "http://127.0.0.1:1", "-token-file", empty}, wantCode: 1, wantText: "-token-file is empty"},
		{name: "multiline token file", args: []string{"-admission-url", "http://127.0.0.1:1", "-token-file", multi}, wantCode: 1, wantText: "control character", forbid: "first-line"},
		{name: "ca without https", args: []string{"-admission-url", "http://127.0.0.1:1", "-ca", badCA}, wantCode: 2, wantText: "-ca requires an https"},
		{name: "missing ca file", args: []string{"-admission-url", "https://127.0.0.1:1", "-ca", missingCA}, wantCode: 1, wantText: "read CA file"},
		{name: "invalid ca file", args: []string{"-admission-url", "https://127.0.0.1:1", "-ca", badCA}, wantCode: 1, wantText: "no certificates"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr lockedBuffer
			code := runPanelContext(context.Background(), tc.args, &stderr)
			if code != tc.wantCode {
				t.Fatalf("code = %d, want %d; stderr = %s", code, tc.wantCode, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantText)
			}
			if tc.forbid != "" && strings.Contains(stderr.String(), tc.forbid) {
				t.Fatalf("stderr echoed token content: %q", stderr.String())
			}
		})
	}
}

func TestRunPanelListenFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	var stderr lockedBuffer
	code := runPanelContext(context.Background(), []string{
		"-listen", listener.Addr().String(),
		"-admission-url", "http://127.0.0.1:1",
	}, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "listen on") {
		t.Fatalf("stderr = %q, want listen error", stderr.String())
	}
}
