package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func probeOptions(serverURL, action, pod, expect, tokenValue string) options {
	return options{
		Action:    action,
		APIURL:    serverURL,
		Namespace: "team-a",
		Pod:       pod,
		Token:     tokenValue,
		Expect:    expect,
		Timeout:   2 * time.Second,
	}
}

func TestParseOptionsRejectsInvalidArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"missing action", []string{"-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token"}},
		{"unknown action", []string{"-action", "delete", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token"}},
		{"missing api url", []string{"-action", "evict", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token"}},
		{"missing namespace", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-pod", "web-0", "-token", "probe-token"}},
		{"missing pod", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-token", "probe-token"}},
		{"invalid namespace", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "Team-A", "-pod", "web-0", "-token", "probe-token"}},
		{"invalid pod", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "../web", "-token", "probe-token"}},
		{"missing token", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0"}},
		{"both token sources", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token", "-token-file", "token.txt"}},
		{"unknown expectation", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token", "-expect", "conflict"}},
		{"hook with throttled expectation", []string{"-action", "hook", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token", "-expect", "throttled"}},
		{"zero timeout", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token", "-timeout", "0s"}},
		{"negative timeout", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token", "-timeout", "-1s"}},
		{"positional argument", []string{"-action", "evict", "-api-url", "https://127.0.0.1:6443", "-namespace", "team-a", "-pod", "web-0", "-token", "probe-token", "extra"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseOptions(tc.args); err == nil {
				t.Fatalf("parseOptions(%v) succeeded, want error", tc.args)
			}
		})
	}
}

func TestParseOptionsAcceptsValidFlags(t *testing.T) {
	cfg, err := parseOptions([]string{
		"-action", "hook",
		"-api-url", "https://127.0.0.1:6443",
		"-namespace", "team-a",
		"-pod", "web-0",
		"-token-file", "token.txt",
		"-ca-file", "ca.crt",
		"-timeout", "5s",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Action != actionHook || cfg.APIURL != "https://127.0.0.1:6443" ||
		cfg.Namespace != "team-a" || cfg.Pod != "web-0" ||
		cfg.TokenFile != "token.txt" || cfg.CAFile != "ca.crt" ||
		cfg.Expect != expectAccepted || cfg.Timeout != 5*time.Second {
		t.Fatalf("parsed options = %+v", cfg)
	}
}

func TestResolveTokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveToken(options{TokenFile: path})
	if err != nil || got != "file-token" {
		t.Fatalf("resolveToken = %q, %v, want file-token", got, err)
	}
	if _, err := resolveToken(options{TokenFile: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("missing token file succeeded")
	}
	emptyPath := filepath.Join(dir, "empty")
	if err := os.WriteFile(emptyPath, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveToken(options{TokenFile: emptyPath}); err == nil {
		t.Fatal("empty token file succeeded")
	}
	if _, err := resolveToken(options{TokenFile: dir}); err == nil {
		t.Fatal("directory token file succeeded")
	}
	largePath := filepath.Join(dir, "large")
	if err := os.WriteFile(largePath, []byte(strings.Repeat("a", maxTokenFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveToken(options{TokenFile: largePath}); err == nil {
		t.Fatal("oversized token file succeeded")
	}
}

func TestRunProbeRejectsInvalidTokenWithoutLeaking(t *testing.T) {
	tokenValue := "bad " + strings.Repeat("z", 16)
	cfg := probeOptions("http://127.0.0.1:6443", actionEvict, "web-0", expectAccepted, tokenValue)
	if _, err := runProbe(context.Background(), cfg); err == nil {
		t.Fatal("invalid token succeeded")
	} else if strings.Contains(err.Error(), "zzzz") || strings.Contains(err.Error(), "bad ") {
		t.Fatalf("invalid token error leaked token material: %v", err)
	}
}

func TestEvictProbeAccepted(t *testing.T) {
	type captured struct {
		method string
		path   string
		auth   string
		body   map[string]any
	}
	requests := make(chan captured, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		requests <- captured{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Success"}`)
	}))
	defer server.Close()
	summary, err := runProbe(context.Background(), probeOptions(server.URL, actionEvict, "web-0", expectAccepted, "probe-token"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "outcome=accepted") || !strings.Contains(summary, "status=201") {
		t.Fatalf("summary = %q", summary)
	}
	if strings.Contains(summary, "probe-token") {
		t.Fatalf("summary leaked token: %q", summary)
	}
	got := <-requests
	if got.method != http.MethodPost || got.path != "/api/v1/namespaces/team-a/pods/web-0/eviction" || got.auth != "Bearer probe-token" {
		t.Fatalf("request = %+v", got)
	}
	if got.body["apiVersion"] != "policy/v1" || got.body["kind"] != "Eviction" {
		t.Fatalf("body = %+v", got.body)
	}
	metadata, _ := got.body["metadata"].(map[string]any)
	if metadata["namespace"] != "team-a" || metadata["name"] != "web-0" {
		t.Fatalf("metadata = %+v", metadata)
	}
}

func TestEvictProbeExpectations(t *testing.T) {
	const pdbMessage = "Cannot evict pod as it would violate the pod's disruption budget."
	cases := []struct {
		name         string
		status       int
		body         string
		expect       string
		wantOutcome  string
		wantError    bool
		wantErrorSub string
	}{
		{
			name:        "pdb rejection expected",
			status:      http.StatusTooManyRequests,
			body:        `{"kind":"Status","status":"Failure","reason":"TooManyRequests","message":"` + pdbMessage + `","code":429}`,
			expect:      expectPDB,
			wantOutcome: "outcome=pdb",
		},
		{
			name:        "generic throttle accepted by throttled expectation",
			status:      http.StatusTooManyRequests,
			body:        `{"kind":"Status","status":"Failure","reason":"TooManyRequests","message":"rate limited","code":429}`,
			expect:      expectThrottled,
			wantOutcome: "outcome=throttled",
		},
		{
			name:         "generic throttle does not satisfy pdb expectation",
			status:       http.StatusTooManyRequests,
			body:         `{"kind":"Status","status":"Failure","reason":"TooManyRequests","message":"rate limited","code":429}`,
			expect:       expectPDB,
			wantError:    true,
			wantErrorSub: "want pdb",
		},
		{
			name:         "pdb rejection is not accepted",
			status:       http.StatusTooManyRequests,
			body:         `{"kind":"Status","status":"Failure","reason":"TooManyRequests","message":"` + pdbMessage + `","code":429}`,
			expect:       expectAccepted,
			wantError:    true,
			wantErrorSub: "outcome=throttled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			summary, err := runProbe(context.Background(), probeOptions(server.URL, actionEvict, "web-0", tc.expect, "throttle-token"))
			if tc.wantError {
				if err == nil {
					t.Fatalf("runProbe succeeded with summary %q, want error", summary)
				}
				if !strings.Contains(err.Error(), tc.wantErrorSub) {
					t.Fatalf("error = %q, want substring %q", err, tc.wantErrorSub)
				}
				if strings.Contains(err.Error(), "throttle-token") {
					t.Fatalf("error leaked token: %q", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(summary, tc.wantOutcome) || !strings.Contains(summary, "status=429") {
				t.Fatalf("summary = %q, want %s status=429", summary, tc.wantOutcome)
			}
			if strings.Contains(summary, "throttle-token") {
				t.Fatalf("summary leaked token: %q", summary)
			}
		})
	}
}

func TestEvictProbeAcceptedMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	if _, err := runProbe(context.Background(), probeOptions(server.URL, actionEvict, "web-0", expectPDB, "mismatch-token")); err == nil {
		t.Fatal("accepted eviction satisfied pdb expectation")
	} else if !strings.Contains(err.Error(), "want pdb") {
		t.Fatalf("error = %q", err)
	}
}

func TestHookProbeUsesEvictionClient(t *testing.T) {
	type captured struct {
		path string
		auth string
		body map[string]any
	}
	requests := make(chan captured, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		requests <- captured{path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	summary, err := runProbe(context.Background(), probeOptions(server.URL, actionHook, "hook-victim", expectAccepted, "hook-token-x"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"action=hook", "outcome=accepted", "victim_state=failed", "incoming_state=active"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary = %q, missing %q", summary, want)
		}
	}
	if strings.Contains(summary, "hook-token-x") {
		t.Fatalf("summary leaked token: %q", summary)
	}
	got := <-requests
	if got.path != "/api/v1/namespaces/team-a/pods/hook-victim/eviction" || got.auth != "Bearer hook-token-x" {
		t.Fatalf("request = %+v", got)
	}
	if got.body["kind"] != "Eviction" {
		t.Fatalf("body = %+v", got.body)
	}
}

func TestHookProbeRemoteFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","reason":"TooManyRequests","message":"Cannot evict pod as it would violate the pod's disruption budget.","code":429}`)
	}))
	defer server.Close()
	summary, err := runProbe(context.Background(), probeOptions(server.URL, actionHook, "hook-victim", expectAccepted, "hook-fail-token"))
	if err == nil {
		t.Fatalf("hook probe succeeded with summary %q, want error", summary)
	}
	if !strings.Contains(err.Error(), "outcome=throttled") || !strings.Contains(err.Error(), "hook probe") {
		t.Fatalf("error = %q, want hook throttled classification", err)
	}
	if strings.Contains(err.Error(), "hook-fail-token") {
		t.Fatalf("error leaked token: %q", err)
	}
}

func TestEvictionProbeRedactsTokenFromServerErrors(t *testing.T) {
	tokenValue := strings.Repeat("s", 24)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tokenValue {
			t.Errorf("authorization header mismatch")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"status":"Failure","reason":"InternalError","message":"echoed `+tokenValue+`"}`)
	}))
	defer server.Close()
	summary, err := runProbe(context.Background(), probeOptions(server.URL, actionEvict, "web-0", expectAccepted, tokenValue))
	if err == nil {
		t.Fatalf("error response succeeded with summary %q", summary)
	}
	if strings.Contains(err.Error(), tokenValue) || strings.Contains(summary, tokenValue) {
		t.Fatalf("token leaked: err=%q summary=%q", err, summary)
	}
}

func TestRunProbeTLSWithCAFile(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	caPath := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := probeOptions(server.URL, actionEvict, "web-0", expectAccepted, "tls-probe-token")
	cfg.CAFile = caPath
	if _, err := runProbe(context.Background(), cfg); err != nil {
		t.Fatalf("TLS probe with CA file failed: %v", err)
	}
	cfg.CAFile = ""
	if _, err := runProbe(context.Background(), cfg); err == nil {
		t.Fatal("TLS probe without CA succeeded")
	}
}
