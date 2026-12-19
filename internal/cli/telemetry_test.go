package cli

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func TestTelemetryCollectPushes(t *testing.T) {
	var snapshot telemetry.Snapshot
	var method, authorization, nodeQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		authorization = r.Header.Get("Authorization")
		nodeQuery = r.URL.Query().Get("node")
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
	if nodeQuery != "node-0" {
		t.Fatalf("node query = %q, want node-0 appended by the CLI", nodeQuery)
	}
	if len(snapshot.Cards) != 2 || snapshot.Cards[0].ID != "node-0/card-0" {
		t.Fatalf("pushed snapshot = %+v", snapshot)
	}
	if !strings.Contains(stdout.String(), "pushed 2 card(s)") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestTelemetryCollectDeclaredSensitiveRoundTrip(t *testing.T) {
	var snapshot telemetry.Snapshot
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&snapshot); err != nil {
			t.Errorf("decode pushed snapshot: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	declared := filepath.Join(dir, "declared.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declared, []byte(`{"cards":{"node-0/card-0":{"declared_free_mib":6144,"used_slices":2,"sensitive_used_mib":512}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-declared-file", declared, "-push-url", server.URL,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if snapshot.Cards[0].SensitiveUsedMiB != 512 {
		t.Fatalf("sensitive used did not round-trip: %+v", snapshot.Cards[0])
	}
	if snapshot.Cards[0].DeclaredFreeMiB == nil || *snapshot.Cards[0].DeclaredFreeMiB != 6144 {
		t.Fatalf("declared free did not round-trip: %+v", snapshot.Cards[0])
	}
}

func TestTelemetryCollectRejectsMismatchedPushNode(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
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
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-push-url", server.URL + "/admin/telemetry?node=node-1",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "does not match") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if requests != 0 {
		t.Fatalf("mismatched push sent %d request(s)", requests)
	}
}

func TestTelemetryCollectAcceptsMatchingPushNode(t *testing.T) {
	var nodeQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nodeQuery = r.URL.Query().Get("node")
		w.WriteHeader(http.StatusOK)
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
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-push-url", server.URL + "/admin/telemetry?node=node-0",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if nodeQuery != "node-0" {
		t.Fatalf("node query = %q", nodeQuery)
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

func TestTelemetryCollectExplicitSampledAtPropagatesToFileAndPush(t *testing.T) {
	var pushed telemetry.Snapshot
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&pushed); err != nil {
			t.Errorf("decode pushed snapshot: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const sampleAt int64 = 1_700_000_000_000
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-sampled-at", strconv.FormatInt(sampleAt, 10), "-push-url", server.URL,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if pushed.SampledAtMillis != sampleAt || len(pushed.Cards) != 1 || pushed.Cards[0].SampledAtMillis != sampleAt {
		t.Fatalf("pushed snapshot timestamp = %+v, want %d", pushed, sampleAt)
	}
	cards, snapshot, err := telemetry.Load(output, sampleAt, 0)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SampledAtMillis != sampleAt || len(cards) != 1 || cards[0].MeasuredAtMillis != sampleAt {
		t.Fatalf("file snapshot timestamp = %+v, cards = %+v, want %d", snapshot, cards, sampleAt)
	}
	staleCards, _, err := telemetry.Load(output, sampleAt+10_000, 1_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(staleCards) != 1 || !staleCards[0].Stale {
		t.Fatalf("explicit old sample was not stale under max-age: %+v", staleCards)
	}
}

func TestTelemetryCollectDefaultSampledAtIsConservative(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UnixMilli()
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
	}, &stdout, &stderr)
	after := time.Now().UnixMilli()
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot telemetry.Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.SampledAtMillis < before || snapshot.SampledAtMillis > after {
		t.Fatalf("default timestamp = %d, want within [%d, %d]", snapshot.SampledAtMillis, before, after)
	}
	if len(snapshot.Cards) != 1 || snapshot.Cards[0].SampledAtMillis != snapshot.SampledAtMillis {
		t.Fatalf("card timestamps = %+v, want %d", snapshot.Cards, snapshot.SampledAtMillis)
	}
}

func TestTelemetryCollectRejectsInvalidSampledAt(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{"zero", "0"},
		{"negative", "-1"},
		{"future", strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)},
		{"not a number", "abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "gpu.csv")
			output := filepath.Join(dir, "snapshot.json")
			if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := runTelemetry([]string{
				"collect", "-input", input, "-output", output, "-node", "node-0",
				"-sampled-at", tc.value,
			}, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("runTelemetry accepted -sampled-at %q", tc.value)
			}
			if !strings.Contains(stderr.String(), "sampled-at") {
				t.Fatalf("stderr = %q, want sampled-at error", stderr.String())
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("invalid -sampled-at wrote output snapshot: %v", err)
			}
		})
	}
}

func TestTelemetryCollectPushCA(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	dir := t.TempDir()
	caPath := filepath.Join(dir, "push-ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "gpu.csv")
	output := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-push-url", server.URL, "-push-ca", caPath,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("collect with CA code = %d, stderr = %s", code, stderr.String())
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}

	stderr.Reset()
	code = runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-push-url", server.URL,
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("collect without CA code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "push") {
		t.Fatalf("stderr without CA = %q", stderr.String())
	}
	if requests != 1 {
		t.Fatalf("untrusted push reached server; requests = %d", requests)
	}

	badCA := filepath.Join(dir, "bad-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	code = runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-push-url", server.URL, "-push-ca", badCA,
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("collect with bad CA code = %d, want 1", code)
	}

	stderr.Reset()
	code = runTelemetry([]string{
		"collect", "-input", input, "-output", output, "-node", "node-0",
		"-push-url", "http://example.test", "-push-ca", caPath,
	}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "requires an https") {
		t.Fatalf("http push with CA code = %d, stderr = %s", code, stderr.String())
	}
}

func TestTelemetryCollectFromDCGMURL(t *testing.T) {
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("DCGM_FI_DEV_FB_TOTAL{gpu=\"0\",node=\"node-0\"} 8589934592\n" +
			"DCGM_FI_DEV_FB_FREE{gpu=\"0\",node=\"node-0\"} 4294967296\n" +
			"DCGM_FI_DEV_FB_USED{gpu=\"0\",node=\"node-0\"} 4294967296\n"))
	}))
	defer server.Close()
	t.Setenv("TEST_DCGM_TOKEN", "dcgm-secret")
	output := filepath.Join(t.TempDir(), "snapshot.json")
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-dcgm-url", server.URL, "-output", output, "-node", "node-0",
		"-slice-count", "4", "-dcgm-token-env", "TEST_DCGM_TOKEN",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if auth != "Bearer dcgm-secret" {
		t.Fatalf("authorization = %q", auth)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	var snapshot telemetry.Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if len(snapshot.Cards) != 1 || snapshot.Cards[0].ID != "node-0/card-0" ||
		snapshot.Cards[0].MemoryMiB != 8192 || snapshot.Cards[0].FreeMiB != 4096 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if !strings.Contains(stdout.String(), "wrote 1 card(s)") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestTelemetryCollectRejectsDCGMURLWithInput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runTelemetry([]string{
		"collect", "-dcgm-url", "http://127.0.0.1:1/metrics", "-input", "-", "-output", "out.json", "-node", "node-0",
	}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "cannot be combined") {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
}
