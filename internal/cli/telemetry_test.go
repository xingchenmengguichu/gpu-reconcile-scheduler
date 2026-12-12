package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestTelemetryCollectPushes(t *testing.T) {
	var snapshot telemetry.Snapshot
	var method, authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		authorization = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&snapshot); err != nil {
			t.Errorf("decode pushed snapshot: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n1, 24564, 100, 24464\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_PUSH_TOKEN", "secret")

	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-push-url", server.URL, "-push-token-env", "TEST_PUSH_TOKEN",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if method != http.MethodPost {
		t.Fatalf("method = %q, want POST", method)
	}
	if authorization != "Bearer secret" {
		t.Fatalf("authorization = %q", authorization)
	}
	if len(snapshot.Cards) != 2 || snapshot.Cards[0].ID != "card-0" {
		t.Fatalf("pushed snapshot = %+v", snapshot)
	}
	if !strings.Contains(stdout.String(), "pushed 2 card(s)") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestTelemetryCollectPushFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer server.Close()

	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0", "-push-url", server.URL,
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "401") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestTelemetryCollectRejectsInvalidPushURL(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0", "-push-url", "ftp://example.test",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "http or https") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}
