package preempt

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func int64Pointer(value int64) *int64 { return &value }

type evictionRequestCapture struct {
	method      string
	path        string
	rawQuery    string
	contentType string
	accept      string
	auth        string
	body        map[string]any
}

func decodeEvictionBody(raw []byte) map[string]any {
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	return body
}

func TestEvictionClientEvictPodSuccess(t *testing.T) {
	cases := []struct {
		name       string
		baseSuffix string
		status     int
	}{
		{"root 201", "", http.StatusCreated},
		{"prefixed 200", "/kube/", http.StatusOK},
		{"root 202", "", http.StatusAccepted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			captured := make(chan evictionRequestCapture, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				captured <- evictionRequestCapture{
					method:      r.Method,
					path:        r.URL.Path,
					rawQuery:    r.URL.RawQuery,
					contentType: r.Header.Get("Content-Type"),
					accept:      r.Header.Get("Accept"),
					auth:        r.Header.Get("Authorization"),
					body:        decodeEvictionBody(raw),
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Success","code":201}`)
			}))
			defer server.Close()

			client, err := NewEvictionClient(EvictionClientConfig{
				BaseURL:     server.URL + tc.baseSuffix,
				BearerToken: "test-token",
				Timeout:     2 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{
				GracePeriodSeconds: int64Pointer(0),
				Preconditions:      &EvictionPreconditions{UID: "uid-123", ResourceVersion: "42"},
				PropagationPolicy:  "Background",
				DryRun:             []string{"All"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.StatusCode != tc.status {
				t.Fatalf("result = %+v, want status %d", result, tc.status)
			}
			got := <-captured
			wantPath := "/api/v1/namespaces/team-a/pods/web-0/eviction"
			if tc.baseSuffix != "" {
				wantPath = "/kube" + wantPath
			}
			if got.method != http.MethodPost || got.path != wantPath || got.rawQuery != "" {
				t.Fatalf("request = %+v, want POST %s with no query", got, wantPath)
			}
			if got.contentType != "application/json" || got.accept != "application/json" {
				t.Fatalf("content headers = %q / %q", got.contentType, got.accept)
			}
			if got.auth != "Bearer test-token" {
				t.Fatalf("authorization = %q", got.auth)
			}
			if got.body["apiVersion"] != "policy/v1" || got.body["kind"] != "Eviction" {
				t.Fatalf("body type meta = %+v", got.body)
			}
			metadata, _ := got.body["metadata"].(map[string]any)
			if metadata["name"] != "web-0" || metadata["namespace"] != "team-a" {
				t.Fatalf("metadata = %+v", metadata)
			}
			deleteOptions, _ := got.body["deleteOptions"].(map[string]any)
			if deleteOptions == nil {
				t.Fatalf("deleteOptions missing: %+v", got.body)
			}
			if grace, ok := deleteOptions["gracePeriodSeconds"]; !ok || grace != float64(0) {
				t.Fatalf("gracePeriodSeconds = %v (present=%v), want explicit 0", grace, ok)
			}
			preconditions, _ := deleteOptions["preconditions"].(map[string]any)
			if preconditions["uid"] != "uid-123" || preconditions["resourceVersion"] != "42" {
				t.Fatalf("preconditions = %+v", preconditions)
			}
			if deleteOptions["propagationPolicy"] != "Background" {
				t.Fatalf("deleteOptions = %+v", deleteOptions)
			}
			dryRun, _ := deleteOptions["dryRun"].([]any)
			if len(dryRun) != 1 || dryRun[0] != "All" {
				t.Fatalf("dryRun = %+v", deleteOptions["dryRun"])
			}
		})
	}
}

func TestEvictionClientOmitsEmptyDeleteOptions(t *testing.T) {
	bodies := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies <- decodeEvictionBody(raw)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{}); err != nil {
		t.Fatal(err)
	}
	body := <-bodies
	if _, present := body["deleteOptions"]; present {
		t.Fatalf("empty options emitted deleteOptions: %+v", body)
	}
}

func TestEvictionClientAcceptsValidKubernetesNames(t *testing.T) {
	paths := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.EscapedPath()
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL + "/prefix", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	longPod := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	cases := []struct{ namespace, pod string }{
		{"a", "a"},
		{"team-1", "web.0.api"},
		{strings.Repeat("n", 63), strings.Repeat("p", 63)},
		{"default", longPod},
	}
	for _, tc := range cases {
		if _, err := client.EvictPod(context.Background(), tc.namespace, tc.pod, EvictionOptions{}); err != nil {
			t.Fatalf("valid names %q/%q rejected: %v", tc.namespace, tc.pod, err)
		}
		want := "/prefix/api/v1/namespaces/" + tc.namespace + "/pods/" + tc.pod + "/eviction"
		if got := <-paths; got != want {
			t.Fatalf("path = %q, want %q", got, want)
		}
	}
}

func TestNewEvictionClientRejectsInvalidConfig(t *testing.T) {
	baseURLs := []string{
		"",
		" ",
		" http://127.0.0.1:8080",
		"http://127.0.0.1:8080 ",
		"not-a-url",
		"://bad",
		"http://",
		"http:///path",
		"ftp://127.0.0.1:8080",
		"file:///tmp/ca.pem",
		"http://user:pass@127.0.0.1:8080",
		"http://127.0.0.1:8080?x=1",
		"http://127.0.0.1:8080/?",
		"http://127.0.0.1:8080#frag",
		"http://127.0.0.1:8080/#",
		"http://127.0.0.1:8080/../admin",
		"http://127.0.0.1:8080/prefix/./admin",
		"http://127.0.0.1:8080/%2e%2e/admin",
		"http://127.0.0.1:8080/pa th",
		"http://127.0.0.1:8080/\n",
		"http://127.0.0.1:8080\\@evil",
		"http://host:notaport",
	}
	for i, raw := range baseURLs {
		t.Run(fmt.Sprintf("base-url-%d", i), func(t *testing.T) {
			if _, err := NewEvictionClient(EvictionClientConfig{BaseURL: raw}); !errors.Is(err, ErrInvalidEvictionConfig) {
				t.Fatalf("NewEvictionClient(%q) err = %v, want ErrInvalidEvictionConfig", raw, err)
			}
		})
	}
	for _, raw := range []string{"http://127.0.0.1:8080", "https://kube.example:6443/prefix/"} {
		if _, err := NewEvictionClient(EvictionClientConfig{BaseURL: raw}); err != nil {
			t.Fatalf("valid base URL %q rejected: %v", raw, err)
		}
	}
	if _, err := NewEvictionClient(EvictionClientConfig{BaseURL: "http://127.0.0.1:8080", Timeout: -time.Second}); !errors.Is(err, ErrInvalidEvictionConfig) {
		t.Fatalf("negative timeout err = %v", err)
	}
	if _, err := NewEvictionClient(EvictionClientConfig{BaseURL: "http://127.0.0.1:8080", CAPEM: []byte("not a pem")}); !errors.Is(err, ErrInvalidEvictionConfig) {
		t.Fatalf("invalid CA PEM err = %v", err)
	}
	if _, err := NewEvictionClient(EvictionClientConfig{BaseURL: "http://127.0.0.1:8080", CAPEM: []byte("x"), CAFile: "ca.pem"}); !errors.Is(err, ErrInvalidEvictionConfig) {
		t.Fatalf("mutually exclusive CA err = %v", err)
	}
	if _, err := NewEvictionClient(EvictionClientConfig{BaseURL: "http://127.0.0.1:8080", CAFile: filepath.Join(t.TempDir(), "missing.pem")}); !errors.Is(err, ErrInvalidEvictionConfig) {
		t.Fatalf("missing CA file err = %v", err)
	}
	tokenSecrets := []string{"line1\r\nline2", "has space", "tok\x7fdel", "tokén"}
	for i, secret := range tokenSecrets {
		_, err := NewEvictionClient(EvictionClientConfig{BaseURL: "http://127.0.0.1:8080", BearerToken: secret})
		if !errors.Is(err, ErrInvalidEvictionConfig) {
			t.Fatalf("invalid bearer token %d err = %v", i, err)
		}
		if secret != "tokén" && (strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "line1") || strings.Contains(err.Error(), "line2")) {
			t.Fatalf("invalid token %d error leaked token material: %v", i, err)
		}
	}
	var nilClient *EvictionClient
	if _, err := nilClient.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{}); !errors.Is(err, ErrInvalidEvictionConfig) {
		t.Fatalf("nil client err = %v", err)
	}
	if got := fmt.Sprintf("%v", nilClient); got != "<nil>" {
		t.Fatalf("nil client formatting = %q", got)
	}
}

func TestEvictionClientRejectsInvalidTargets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid target reached HTTP server: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	badNamespaces := []string{
		"", "a/b", "../x", "..", ".", "default/", "Default", "with space",
		"a..b", "a_b", "-bad", "bad-", strings.Repeat("a", 64),
		"a%2fb", "a?b", "a#b", "a\\b", "ns\n", "ns\x00", "é",
	}
	for i, namespace := range badNamespaces {
		t.Run(fmt.Sprintf("namespace-%d", i), func(t *testing.T) {
			if _, err := client.EvictPod(context.Background(), namespace, "pod-1", EvictionOptions{}); !errors.Is(err, ErrInvalidEvictionTarget) {
				t.Fatalf("namespace %q err = %v, want ErrInvalidEvictionTarget", namespace, err)
			}
		})
	}
	badPods := []string{
		"", "a/b", "../x", "..", ".", "pod..name", ".pod", "pod.",
		"Pod", "pod name", "a_b", "-pod", "pod-", strings.Repeat("a", 254),
		strings.Repeat("a", 64) + ".b", "a." + strings.Repeat("b", 64),
		"pod%2fname", "pod?x", "pod#x", "pod\\x", "pod\n", "pöd",
	}
	for i, podName := range badPods {
		t.Run(fmt.Sprintf("pod-%d", i), func(t *testing.T) {
			if _, err := client.EvictPod(context.Background(), "team-a", podName, EvictionOptions{}); !errors.Is(err, ErrInvalidEvictionTarget) {
				t.Fatalf("pod %q err = %v, want ErrInvalidEvictionTarget", podName, err)
			}
		})
	}
}

func TestEvictionClientRejectsInvalidOptions(t *testing.T) {
	calls := make(chan struct{}, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- struct{}{}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	badOptions := []EvictionOptions{
		{GracePeriodSeconds: int64Pointer(-1)},
		{PropagationPolicy: "Immediate"},
		{DryRun: []string{""}},
	}
	for i, opts := range badOptions {
		if _, err := client.EvictPod(context.Background(), "team-a", "web-0", opts); !errors.Is(err, ErrInvalidEvictionOptions) {
			t.Fatalf("option case %d err = %v, want ErrInvalidEvictionOptions", i, err)
		}
	}
	select {
	case <-calls:
		t.Fatal("invalid options reached HTTP server")
	default:
	}
}

func TestPodRefFromPodID(t *testing.T) {
	ref, err := PodRefFromPodID("team-a/web.0")
	if err != nil || ref != (PodRef{Namespace: "team-a", Name: "web.0"}) {
		t.Fatalf("PodRefFromPodID valid = %+v, %v", ref, err)
	}
	for _, bad := range []string{"", "pod", "team-a/", "/pod", "a/b/c", "Team/pod", "team/pod name", "team/pod\\x", "team/../pod"} {
		if _, err := PodRefFromPodID(bad); !errors.Is(err, ErrInvalidEvictionTarget) {
			t.Fatalf("PodRefFromPodID(%q) err = %v, want ErrInvalidEvictionTarget", bad, err)
		}
	}
}

func TestEvictionClientStatusMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		sentinel error
		reason   string
		message  string
	}{
		{
			name:     "404 not found",
			status:   http.StatusNotFound,
			body:     `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"pods \"web-0\" not found","reason":"NotFound","code":404}`,
			sentinel: ErrEvictionNotFound,
			reason:   "NotFound",
			message:  `pods "web-0" not found`,
		},
		{
			name:     "409 conflict",
			status:   http.StatusConflict,
			body:     `{"status":"Failure","reason":"Conflict","message":"pod is protected"}`,
			sentinel: ErrEvictionConflict,
			reason:   "Conflict",
			message:  "pod is protected",
		},
		{
			name:     "429 throttled",
			status:   http.StatusTooManyRequests,
			body:     `{"status":"Failure","reason":"TooManyRequests","message":"Cannot evict pod as it would violate the pod's disruption budget"}`,
			sentinel: ErrEvictionTooManyRequests,
			reason:   "TooManyRequests",
			message:  "Cannot evict pod as it would violate the pod's disruption budget",
		},
		{
			name:     "500 internal error",
			status:   http.StatusInternalServerError,
			body:     `{"status":"Failure","reason":"InternalError","message":"boom"}`,
			sentinel: ErrEvictionUnexpectedStatus,
			reason:   "InternalError",
			message:  "boom",
		},
		{
			name:     "403 forbidden",
			status:   http.StatusForbidden,
			body:     `{"status":"Failure","reason":"Forbidden","message":"forbidden"}`,
			sentinel: ErrEvictionUnexpectedStatus,
			reason:   "Forbidden",
			message:  "forbidden",
		},
		{
			name:     "503 plain text",
			status:   http.StatusServiceUnavailable,
			body:     "upstream unavailable",
			sentinel: ErrEvictionUnexpectedStatus,
			message:  "upstream unavailable",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 2 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{})
			if err == nil {
				t.Fatalf("status %d returned nil error and result %+v", tc.status, result)
			}
			if result != (EvictionResult{}) {
				t.Fatalf("failed call returned result %+v", result)
			}
			var statusErr *EvictionStatusError
			if !errors.As(err, &statusErr) {
				t.Fatalf("error = %T %v, want *EvictionStatusError", err, err)
			}
			if statusErr.StatusCode != tc.status || statusErr.Reason != tc.reason || statusErr.Message != tc.message {
				t.Fatalf("status error = %+v, want status=%d reason=%q message=%q", statusErr, tc.status, tc.reason, tc.message)
			}
			if !errors.Is(err, tc.sentinel) {
				t.Fatalf("errors.Is(%v, %v) = false", err, tc.sentinel)
			}
			if strings.Contains(err.Error(), "test-token") {
				t.Fatalf("error leaked token: %v", err)
			}
		})
	}
}

func TestEvictionClientTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		case <-time.After(2 * time.Second):
		}
	}))
	defer server.Close()
	defer close(release)
	client, err := NewEvictionClient(EvictionClientConfig{
		BaseURL:     server.URL,
		BearerToken: "timeout-secret-token",
		Timeout:     50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("timed-out eviction succeeded")
	}
	if !errors.Is(err, ErrEvictionRequestFailed) {
		t.Fatalf("timeout err = %v, want ErrEvictionRequestFailed", err)
	}
	var netErr net.Error
	if !errors.Is(err, context.DeadlineExceeded) {
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatalf("timeout err = %v, want deadline/timeout classification", err)
		}
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout took %v, want bounded near 50ms", elapsed)
	}
	if strings.Contains(err.Error(), "timeout-secret-token") {
		t.Fatalf("timeout error leaked token: %v", err)
	}
}

func TestEvictionClientHonorsCallerContext(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		case <-time.After(2 * time.Second):
		}
	}))
	defer server.Close()
	defer close(release)
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = client.EvictPod(ctx, "team-a", "web-0", EvictionOptions{})
	if err == nil {
		t.Fatal("canceled context eviction succeeded")
	}
	if !errors.Is(err, ErrEvictionRequestFailed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("context timeout err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("caller context timeout took %v", elapsed)
	}
}

func TestEvictionClientTLSWithCA(t *testing.T) {
	sawTLS := make(chan bool, 4)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawTLS <- r.TLS != nil
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})

	t.Run("inline CAPEM", func(t *testing.T) {
		client, err := NewEvictionClient(EvictionClientConfig{
			BaseURL:     server.URL,
			BearerToken: "tls-token",
			CAPEM:       certPEM,
			Timeout:     2 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{}); err != nil {
			t.Fatalf("TLS eviction with CAPEM failed: %v", err)
		}
		if tlsUsed := <-sawTLS; !tlsUsed {
			t.Fatal("server did not observe TLS")
		}
	})

	t.Run("CAFile", func(t *testing.T) {
		caPath := filepath.Join(t.TempDir(), "ca.crt")
		if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
			t.Fatal(err)
		}
		client, err := NewEvictionClient(EvictionClientConfig{
			BaseURL:     server.URL,
			BearerToken: "tls-token",
			CAFile:      caPath,
			Timeout:     2 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{}); err != nil {
			t.Fatalf("TLS eviction with CAFile failed: %v", err)
		}
		if tlsUsed := <-sawTLS; !tlsUsed {
			t.Fatal("server did not observe TLS")
		}
	})

	t.Run("without CA fails verification", func(t *testing.T) {
		client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 2 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{}); err == nil {
			t.Fatal("TLS eviction without CA unexpectedly succeeded")
		} else if !errors.Is(err, ErrEvictionRequestFailed) {
			t.Fatalf("TLS verification error = %v, want ErrEvictionRequestFailed", err)
		}
	})
}

func TestEvictionClientRedactsTokenFromErrorsAndFormatting(t *testing.T) {
	token := strings.Repeat("k", 24)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"status":"Failure","reason":"Internal`+token+`","message":"failed with token `+token+` in body"}`)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, BearerToken: token, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, formatted := range []string{
		fmt.Sprintf("%v", client),
		fmt.Sprintf("%+v", client),
		fmt.Sprintf("%#v", client),
		client.String(),
	} {
		if strings.Contains(formatted, token) {
			t.Fatalf("formatted client leaked token: %s", formatted)
		}
		if !strings.Contains(formatted, evictionRedactedTokenMarker) {
			t.Fatalf("formatted client missing redaction marker: %s", formatted)
		}
	}
	_, err = client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{})
	if err == nil {
		t.Fatal("error response succeeded")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error string leaked token: %v", err)
	}
	var statusErr *EvictionStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error = %T %v, want *EvictionStatusError", err, err)
	}
	if strings.Contains(statusErr.Reason, token) || strings.Contains(statusErr.Message, token) {
		t.Fatalf("status error fields leaked token: %+v", statusErr)
	}
	if !strings.Contains(statusErr.Message, evictionRedactedTokenMarker) || !strings.Contains(statusErr.Reason, evictionRedactedTokenMarker) {
		t.Fatalf("status error fields missing redaction: %+v", statusErr)
	}
}

func TestEvictionClientDoesNotFollowRedirect(t *testing.T) {
	token := strings.Repeat("r", 24)
	redirected := make(chan string, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusCreated)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/evict", http.StatusFound)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, BearerToken: token, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.EvictPod(context.Background(), "team-a", "web-0", EvictionOptions{})
	if err == nil {
		t.Fatal("redirected eviction succeeded")
	}
	if !errors.Is(err, ErrEvictionUnexpectedStatus) {
		t.Fatalf("redirect err = %v, want ErrEvictionUnexpectedStatus", err)
	}
	var statusErr *EvictionStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusFound {
		t.Fatalf("redirect status error = %+v (%v)", statusErr, err)
	}
	select {
	case auth := <-redirected:
		t.Fatalf("redirect target was contacted with Authorization %q", auth)
	default:
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("redirect error leaked token: %v", err)
	}
}

type singleVictimFixture struct {
	exec      *execute.Executor
	req       Request
	plan      VictimPlan
	placement model.Placement
	victim    model.Lease
}

func newSingleVictimFixture(t *testing.T, victimPodID string) singleVictimFixture {
	t.Helper()
	exec, dir := newPreemptExecutor(t)
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	victim := exec.Bind(model.Pod{ID: victimPodID, Slices: 1, MemoryMiB: 4096}, placement, 10)
	if victim.ID == "" {
		t.Fatal("victim bind failed")
	}
	card, _ := dir.Card("card-a")
	req := Request{
		Pod:  model.Pod{ID: "team-a/incoming", Slices: 1, MemoryMiB: 4096},
		Card: card,
		Victims: []Victim{{
			LeaseID: victim.ID, PodID: victim.PodID, CardID: "card-a",
			MemoryMiB: victim.MemoryMiB, Slices: victim.Slices,
		}},
		Gate: reconcileGate(0),
	}
	plan := Plan(req)
	if !plan.Feasible || len(plan.Order) != 1 || plan.Order[0] != victim.ID {
		t.Fatalf("single victim plan = %+v, want [%s]", plan, victim.ID)
	}
	return singleVictimFixture{exec: exec, req: req, plan: plan, placement: placement, victim: victim}
}

func TestEvictionHookEvictsVictimsThroughClient(t *testing.T) {
	fixture := newPreemptFixture(t)
	var mu sync.Mutex
	var captured []evictionRequestCapture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := decodeEvictionBody(raw)
		mu.Lock()
		captured = append(captured, evictionRequestCapture{
			method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body,
		})
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{
		BaseURL:     server.URL,
		BearerToken: "hook-token",
		Timeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	targets := map[string]PodRef{
		fixture.v1.ID: {Namespace: "team-a", Name: "victim-admin"},
		fixture.v2.ID: {Namespace: "team-b", Name: "victim-worker"},
	}
	var resultLeaseIDs []string
	var resultErrors []error
	hooks, err := NewEvictionHook(EvictionHookConfig{
		Client: client,
		Resolve: func(leaseID string) (PodRef, error) {
			ref, ok := targets[leaseID]
			if !ok {
				return PodRef{}, fmt.Errorf("unknown lease %q", leaseID)
			}
			return ref, nil
		},
		Request: EvictionOptions{GracePeriodSeconds: int64Pointer(30)},
		OnResult: func(leaseID string, err error) {
			resultLeaseIDs = append(resultLeaseIDs, leaseID)
			resultErrors = append(resultErrors, err)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ExecuteWithHooks(fixture.exec, fixture.req, fixture.plan, fixture.placement, 100, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Evicted) != len(fixture.plan.Order) || result.LeaseID == "" {
		t.Fatalf("result = %+v", result)
	}
	for _, leaseID := range fixture.plan.Order {
		lease, ok := fixture.exec.Leases.Get(leaseID)
		if !ok || lease.State != model.LeaseFailed {
			t.Fatalf("victim %s state = %+v ok=%v, want failed", leaseID, lease, ok)
		}
	}
	incoming, ok := fixture.exec.Leases.Get(result.LeaseID)
	if !ok || incoming.State != model.LeaseActive || incoming.PodID != "incoming" {
		t.Fatalf("incoming lease = %+v ok=%v", incoming, ok)
	}
	card, _ := fixture.dir.Card("card-a")
	if card.UsedSlices != 1 || card.DeclaredFreeMiB != 0 || card.MeasuredFreeMiB != 0 {
		t.Fatalf("card after preemption = %+v", card)
	}
	if len(resultLeaseIDs) != len(fixture.plan.Order) {
		t.Fatalf("OnResult calls = %d, want %d", len(resultLeaseIDs), len(fixture.plan.Order))
	}
	for i, leaseID := range resultLeaseIDs {
		if leaseID != fixture.plan.Order[i] || resultErrors[i] != nil {
			t.Fatalf("OnResult[%d] = (%q, %v), want (%q, nil)", i, leaseID, resultErrors[i], fixture.plan.Order[i])
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(captured) != len(fixture.plan.Order) {
		t.Fatalf("HTTP requests = %d, want %d", len(captured), len(fixture.plan.Order))
	}
	for i, leaseID := range fixture.plan.Order {
		got := captured[i]
		ref := targets[leaseID]
		wantPath := "/api/v1/namespaces/" + ref.Namespace + "/pods/" + ref.Name + "/eviction"
		if got.method != http.MethodPost || got.path != wantPath || got.auth != "Bearer hook-token" {
			t.Fatalf("request[%d] = %+v, want POST %s with bearer token", i, got, wantPath)
		}
		if got.body["apiVersion"] != "policy/v1" || got.body["kind"] != "Eviction" {
			t.Fatalf("request[%d] body type = %+v", i, got.body)
		}
		metadata, _ := got.body["metadata"].(map[string]any)
		if metadata["name"] != ref.Name || metadata["namespace"] != ref.Namespace {
			t.Fatalf("request[%d] metadata = %+v", i, metadata)
		}
		deleteOptions, _ := got.body["deleteOptions"].(map[string]any)
		if deleteOptions["gracePeriodSeconds"] != float64(30) {
			t.Fatalf("request[%d] deleteOptions = %+v", i, deleteOptions)
		}
	}
}

func TestEvictionHookFailureRollsBackLocalState(t *testing.T) {
	fixture := newPreemptFixture(t)
	var mu sync.Mutex
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == 1 {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"status":"Failure","reason":"TooManyRequests","message":"disruption budget blocks eviction"}`)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{
		BaseURL:     server.URL,
		BearerToken: "hook-secret-token",
		Timeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	targets := map[string]PodRef{
		fixture.v1.ID: {Namespace: "team-a", Name: "victim-admin"},
		fixture.v2.ID: {Namespace: "team-b", Name: "victim-worker"},
	}
	var resultErrors []error
	hooks, err := NewEvictionHook(EvictionHookConfig{
		Client: client,
		Resolve: func(leaseID string) (PodRef, error) {
			return targets[leaseID], nil
		},
		OnResult: func(leaseID string, err error) {
			resultErrors = append(resultErrors, err)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ExecuteWithHooks(fixture.exec, fixture.req, fixture.plan, fixture.placement, 100, hooks)
	var execErr *ExecutionError
	if !errors.As(err, &execErr) {
		t.Fatalf("error = %v, want *ExecutionError", err)
	}
	if execErr.RollbackErr != nil {
		t.Fatalf("rollback error = %v", execErr.RollbackErr)
	}
	if len(result.Evicted) != 1 || execErr.FailedLease != fixture.plan.Order[1] {
		t.Fatalf("partial result = %+v error = %+v", result, execErr)
	}
	if len(resultErrors) != 2 || resultErrors[0] != nil {
		t.Fatalf("OnResult errors = %v, want [nil, throttled]", resultErrors)
	}
	if !errors.Is(resultErrors[1], ErrEvictionTooManyRequests) {
		t.Fatalf("second OnResult error = %v, want ErrEvictionTooManyRequests", resultErrors[1])
	}
	if strings.Contains(err.Error(), "hook-secret-token") || strings.Contains(resultErrors[1].Error(), "hook-secret-token") {
		t.Fatalf("failure leaked token: %v / %v", err, resultErrors[1])
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("HTTP calls = %d, want 2", gotCalls)
	}
	assertRestored(t, fixture)
}

func TestEvictionHookDefaultResolverUsesLeasePodID(t *testing.T) {
	fixture := newSingleVictimFixture(t, "team-a/victim-1")
	paths := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var resultErr error
	called := false
	hooks, err := NewEvictionHook(EvictionHookConfig{
		Client: client,
		OnResult: func(leaseID string, err error) {
			called = true
			resultErr = err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ExecuteWithHooks(fixture.exec, fixture.req, fixture.plan, fixture.placement, 100, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Evicted) != 1 || result.LeaseID == "" {
		t.Fatalf("result = %+v", result)
	}
	if got := <-paths; got != "/api/v1/namespaces/team-a/pods/victim-1/eviction" {
		t.Fatalf("path = %q", got)
	}
	if !called || resultErr != nil {
		t.Fatalf("OnResult = called:%v err:%v", called, resultErr)
	}
}

func TestEvictionHookDefaultResolverRejectsBarePodID(t *testing.T) {
	fixture := newSingleVictimFixture(t, "victim-bare")
	called := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called <- struct{}{}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: server.URL, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var resultErr error
	hooks, err := NewEvictionHook(EvictionHookConfig{
		Client: client,
		OnResult: func(leaseID string, err error) {
			resultErr = err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ExecuteWithHooks(fixture.exec, fixture.req, fixture.plan, fixture.placement, 100, hooks)
	var execErr *ExecutionError
	if !errors.As(err, &execErr) {
		t.Fatalf("error = %v, want *ExecutionError", err)
	}
	if !errors.Is(resultErr, ErrInvalidEvictionTarget) {
		t.Fatalf("OnResult error = %v, want ErrInvalidEvictionTarget", resultErr)
	}
	select {
	case <-called:
		t.Fatal("bare pod ID reached HTTP server")
	default:
	}
	if lease, ok := fixture.exec.Leases.Get(fixture.victim.ID); !ok || lease.State != model.LeaseActive {
		t.Fatalf("victim changed after rejected eviction: %+v ok=%v", lease, ok)
	}
}

func TestNewEvictionHookRejectsInvalidConfig(t *testing.T) {
	if _, err := NewEvictionHook(EvictionHookConfig{}); !errors.Is(err, ErrInvalidEvictionConfig) {
		t.Fatalf("nil client err = %v", err)
	}
	client, err := NewEvictionClient(EvictionClientConfig{BaseURL: "http://127.0.0.1:8080"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewEvictionHook(EvictionHookConfig{
		Client:  client,
		Request: EvictionOptions{GracePeriodSeconds: int64Pointer(-1)},
	}); !errors.Is(err, ErrInvalidEvictionOptions) {
		t.Fatalf("invalid request err = %v", err)
	}
	var observed []error
	hooks, err := NewEvictionHook(EvictionHookConfig{
		Client: client,
		Resolve: func(leaseID string) (PodRef, error) {
			return PodRef{Namespace: "team-a", Name: "web-0"}, nil
		},
		OnResult: func(leaseID string, err error) {
			observed = append(observed, err)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hooks.Evict == nil {
		t.Fatal("hook did not set Evict")
	}
	if hooks.Bind != nil {
		t.Fatal("hook unexpectedly set Bind")
	}
	if hooks.Evict(nil, "lease-1", 100) {
		t.Fatal("hook accepted a nil transaction")
	}
	if hooks.Evict(&execute.Tx{}, "", 100) {
		t.Fatal("hook accepted an empty lease id")
	}
	if len(observed) != 2 {
		t.Fatalf("OnResult calls = %d, want 2", len(observed))
	}
	for _, err := range observed {
		if !errors.Is(err, ErrInvalidEvictionTarget) {
			t.Fatalf("rejected hook error = %v, want ErrInvalidEvictionTarget", err)
		}
	}
}
