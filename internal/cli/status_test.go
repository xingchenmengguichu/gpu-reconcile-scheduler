package cli

import (
	"bytes"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type statusRequestRecord struct {
	method string
	path   string
	auth   string
}

func statusRecorder() (*sync.Mutex, *[]statusRequestRecord) {
	var mu sync.Mutex
	records := make([]statusRequestRecord, 0, 4)
	return &mu, &records
}

func recordStatusRequest(mu *sync.Mutex, records *[]statusRequestRecord, r *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	*records = append(*records, statusRequestRecord{
		method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"),
	})
}

func TestStatusReadsReadinessAndLeases(t *testing.T) {
	t.Setenv("STATUS_TEST_TOKEN", "status-secret-token")
	mu, records := statusRecorder()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordStatusRequest(mu, records, r)
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/status":
			if r.Header.Get("Authorization") != "Bearer status-secret-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"epoch":2,"revision":5,"live":2,"terminal":1,"leases":[
				{"id":"lease-1","pod_id":"pod-1","node":"node-a","card_id":"card-a","state":"active",
				 "transition_history":[
				   {"sequence":1,"to_state":"pending","operation":"reserve","at_millis":1000,"request_id":"req-1"},
				   {"sequence":2,"from_state":"pending","to_state":"active","operation":"activate","at_millis":1200,"request_id":"req-2"}
				 ]},
				{"id":"lease-legacy","pod_uid":"pod-uid-9","node":"node-b","card_id":"card-b","state":"released"}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "-admission-url", server.URL, "-token-env", "STATUS_TEST_TOKEN"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"ready: true",
		"epoch: 2 revision: 5 live: 2 terminal: 1",
		"ID", "STATE", "POD", "NODE", "CARD", "SEQUENCE", "HISTORY",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output is missing %q:\n%s", want, out)
		}
	}
	var activeLine, legacyLine string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "lease-1 ") || strings.HasPrefix(line, "lease-1\t") {
			activeLine = line
		}
		if strings.HasPrefix(line, "lease-legacy ") || strings.HasPrefix(line, "lease-legacy\t") {
			legacyLine = line
		}
	}
	if fields := strings.Fields(activeLine); len(fields) != 7 ||
		fields[0] != "lease-1" || fields[1] != "active" || fields[2] != "pod-1" ||
		fields[3] != "node-a" || fields[4] != "card-a" || fields[5] != "2" ||
		fields[6] != "reserve>activate" {
		t.Fatalf("active lease row = %q (fields %v)", activeLine, strings.Fields(activeLine))
	}
	if fields := strings.Fields(legacyLine); len(fields) != 7 ||
		fields[0] != "lease-legacy" || fields[1] != "released" || fields[2] != "pod-uid-9" ||
		fields[3] != "node-b" || fields[4] != "card-b" || fields[5] != "-" || fields[6] != "-" {
		t.Fatalf("legacy lease row = %q (fields %v)", legacyLine, strings.Fields(legacyLine))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(*records) != 2 {
		t.Fatalf("requests = %+v, want exactly /readyz and /status", *records)
	}
	for _, record := range *records {
		if record.method != http.MethodGet {
			t.Fatalf("request method = %s, want GET only", record.method)
		}
		if record.auth != "Bearer status-secret-token" {
			t.Fatalf("request %s Authorization = %q, want bearer token from environment", record.path, record.auth)
		}
	}
}

func TestStatusJSONPrintsRawStatusResponse(t *testing.T) {
	t.Setenv("STATUS_TEST_TOKEN", "status-secret-token")
	raw := `{"epoch":1,"leases":[{"id":"lease-a","state":"pending"}]}` + "\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/status":
			_, _ = io.WriteString(w, raw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "-admission-url", server.URL, "-token-env", "STATUS_TEST_TOKEN", "-json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if stdout.String() != raw {
		t.Fatalf("json output = %q, want raw /status response %q", stdout.String(), raw)
	}
}

func TestStatusShowsNotReadyReadiness(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			http.Error(w, "telemetry snapshot is stale", http.StatusServiceUnavailable)
		case "/status":
			_, _ = io.WriteString(w, `{"leases":[{"id":"lease-a","state":"active","pod_id":"pod-a","node":"node-a","card_id":"card-a"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "-admission-url", server.URL}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"ready: false", "503 Service Unavailable", "telemetry snapshot is stale", "lease-a",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestStatusMissingFieldsAreCompatible(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/status":
			_, _ = io.WriteString(w, `{"leases":[{"id":"lease-empty","state":"pending"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "-admission-url", server.URL}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	var row string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(line, "lease-empty ") || strings.HasPrefix(line, "lease-empty\t") {
			row = line
		}
	}
	fields := strings.Fields(row)
	if len(fields) != 7 || fields[0] != "lease-empty" || fields[1] != "pending" ||
		fields[2] != "-" || fields[3] != "-" || fields[4] != "-" ||
		fields[5] != "-" || fields[6] != "-" {
		t.Fatalf("lease row = %q (fields %v), want missing fields rendered as dashes", row, fields)
	}
}

func TestStatusErrorsAreClear(t *testing.T) {
	t.Setenv("STATUS_TEST_TOKEN", "status-secret-token")
	cases := []struct {
		name      string
		handler   http.HandlerFunc
		wantParts []string
		forbid    string
	}{
		{
			name: "unauthorized",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/readyz" {
					w.WriteHeader(http.StatusOK)
					return
				}
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			},
			wantParts: []string{"401 Unauthorized", "unauthorized", "STATUS_TEST_TOKEN"},
			forbid:    "status-secret-token",
		},
		{
			name: "forbidden",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/readyz" {
					w.WriteHeader(http.StatusOK)
					return
				}
				http.Error(w, "forbidden", http.StatusForbidden)
			},
			wantParts: []string{"403 Forbidden", "forbidden", "read-only or owner"},
		},
		{
			name: "server error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/readyz" {
					w.WriteHeader(http.StatusOK)
					return
				}
				http.Error(w, "journal unavailable", http.StatusServiceUnavailable)
			},
			wantParts: []string{"503 Service Unavailable", "journal unavailable"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			defer server.Close()
			var stdout, stderr bytes.Buffer
			code := Run([]string{"status", "-admission-url", server.URL, "-token-env", "STATUS_TEST_TOKEN"}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("code = %d, want 1; stderr = %s", code, stderr.String())
			}
			for _, want := range tc.wantParts {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want substring %q", stderr.String(), want)
				}
			}
			if tc.forbid != "" && strings.Contains(stderr.String(), tc.forbid) {
				t.Fatalf("stderr leaked token: %q", stderr.String())
			}
		})
	}

	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/readyz" {
				w.WriteHeader(http.StatusOK)
				return
			}
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()
		var stdout, stderr bytes.Buffer
		code := Run([]string{"status", "-admission-url", server.URL, "-timeout", "10ms"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("code = %d, want 1; stderr = %s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "timed out") {
			t.Fatalf("stderr = %q, want timeout explanation", stderr.String())
		}
	})
}

func TestStatusFlagValidation(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantText string
	}{
		{name: "missing url", args: []string{"status"}, wantText: "-admission-url is required"},
		{name: "unsupported scheme", args: []string{"status", "-admission-url", "ftp://127.0.0.1:8080"}, wantText: "http or https"},
		{name: "non-positive timeout", args: []string{"status", "-admission-url", "http://127.0.0.1:1", "-timeout", "0s"}, wantText: "-timeout must be > 0"},
		{name: "ca without https", args: []string{"status", "-admission-url", "http://127.0.0.1:1", "-ca", "ca.pem"}, wantText: "-ca requires an https"},
		{name: "token flag rejected", args: []string{"status", "-admission-url", "http://127.0.0.1:1", "-token", "secret"}, wantText: "flag provided but not defined"},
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
		})
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"status", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("status -h code = %d, stderr = %s", code, stderr.String())
	}
	for _, flagName := range []string{"-admission-url", "-token-env", "-ca", "-json", "-timeout"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Fatalf("status -h missing %s: %s", flagName, stderr.String())
		}
	}
}

func TestStatusHTTPSWithCA(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/status":
			_, _ = io.WriteString(w, `{"epoch":1,"leases":[{"id":"lease-tls","state":"active","node":"node-a","card_id":"card-a"}]}`)
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "-admission-url", server.URL, "-ca", caPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "lease-tls") {
		t.Fatalf("output missing lease: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"status", "-admission-url", server.URL}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("https without CA code = %d, want 1; stderr = %s", code, stderr.String())
	}

	badCA := filepath.Join(t.TempDir(), "bad-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"status", "-admission-url", server.URL, "-ca", badCA}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("bad CA code = %d, want 1; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no certificates") {
		t.Fatalf("bad CA stderr = %q, want no certificates", stderr.String())
	}
}

func TestStatusStillPrintsRawJSONWhenNotReady(t *testing.T) {
	raw := `{"leases":[]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			http.Error(w, "telemetry snapshot is stale", http.StatusServiceUnavailable)
		case "/status":
			_, _ = io.WriteString(w, raw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "-admission-url", server.URL, "-json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if stdout.String() != raw {
		t.Fatalf("json output = %q, want %q", stdout.String(), raw)
	}
}
