package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

const catalogTestResponse = `{
  "catalog": {
    "generated_at_millis": 1000,
    "entries": [
      {"cluster":"local","node":"node-a","zone":"zone-a","card_id":"node-a/card-a","status":"ok","declared_free_mib":6144,"measured_free_mib":4096,"gap_mib":2048,"available_free_mib":4096,"declared_free_slices":3,"measured_used_slices":2,"available_free_slices":2,"lease_memory_mib":4096,"lease_slices":2},
      {"cluster":"local","node":"node-b","zone":"zone-b","card_id":"node-b/card-a","status":"stale","declared_free_mib":2048,"measured_free_mib":2048,"gap_mib":0,"available_free_mib":2048,"conflicts":["stale_declared"]}
    ],
    "differences": [
      {"kind":"measured_exceeds_lease","cluster":"local","node":"node-a","card_id":"node-a/card-a","resource":"memory_mib","catalog":2048},
      {"kind":"stale_declared","cluster":"local","node":"node-b","card_id":"node-b/card-a","resource":"memory_mib","catalog":1}
    ],
    "summary": {"total":2,"ok":1,"stale":1,"available_free_mib":6144,"positive_gap_entries":1}
  }
}`

func newCatalogTestServer(t *testing.T, token string) (*httptest.Server, *int) {
	t.Helper()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/catalog" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, catalogTestResponse)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func TestCatalogReadOnlyTableFiltersAndOperationLog(t *testing.T) {
	t.Setenv("CATALOG_TEST_TOKEN", "catalog-secret-token")
	server, requests := newCatalogTestServer(t, "catalog-secret-token")
	logPath := filepath.Join(t.TempDir(), "operations.jsonl")
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"catalog", "-admission-url", server.URL, "-token-env", "CATALOG_TEST_TOKEN",
		"-node", "node-a", "-limit", "1", "-operations-log", logPath,
		"-actor", "ci", "-role", "operator",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "catalog-secret-token") || strings.Contains(stderr.String(), "catalog-secret-token") {
		t.Fatal("catalog output leaked token")
	}
	for _, want := range []string{
		"catalog: entries 1/2 (shown 1) differences 1/2 generated_at=1000",
		"summary: total=2 ok=1 stale=1",
		"CLUSTER", "NODE", "CARD", "ZONE", "STATUS",
		"local", "node-a", "node-a/card-a", "measured_exceeds_lease",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("catalog output missing %q:\n%s", want, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "node-b") {
		t.Fatalf("node filter did not remove node-b:\n%s", stdout.String())
	}
	if *requests != 1 {
		t.Fatalf("requests = %d, want 1", *requests)
	}
	records, err := operations.Read(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("operation records = %+v", records)
	}
	record := records[0]
	if record.Action != "catalog.query" || record.Actor != "ci" || record.Role != "operator" ||
		record.Status != "ok" || record.ExitStatus == nil || *record.ExitStatus != 0 || record.Target != "node-a" {
		t.Fatalf("operation record = %+v", record)
	}
	if len(record.Output) == 0 || !strings.Contains(strings.Join(record.Output, " "), "catalog: entries 1/2") {
		t.Fatalf("operation output = %+v", record.Output)
	}
}

func TestCatalogJSONAndFilterValidation(t *testing.T) {
	t.Setenv("CATALOG_TEST_TOKEN", "catalog-secret-token")
	server, _ := newCatalogTestServer(t, "catalog-secret-token")
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"catalog", "-admission-url", server.URL, "-token-env", "CATALOG_TEST_TOKEN",
		"-json", "-zone", "zone-b", "-status", "stale", "-difference", "stale_declared",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	var decoded catalogCLIResponse
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, stdout.String())
	}
	if !decoded.Available || decoded.TotalEntries != 2 || decoded.MatchedEntries != 1 ||
		len(decoded.Entries) != 1 || decoded.Entries[0].CardID != "node-b/card-a" ||
		decoded.MatchedDifferences != 1 || decoded.Differences[0].Kind != "stale_declared" {
		t.Fatalf("decoded catalog = %+v", decoded)
	}
	for _, args := range [][]string{
		{"catalog", "-admission-url", server.URL, "-limit", "0"},
		{"catalog", "-admission-url", server.URL, "-offset", "-1"},
		{"catalog", "-admission-url", server.URL, "-status", "invalid"},
		{"catalog", "-admission-url", server.URL, "-difference", "invalid"},
		{"catalog", "-admission-url", server.URL, "-timeout", "0s"},
		{"catalog", "-admission-url", server.URL, "extra"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := Run(args, &stdout, &stderr); code != 2 {
			t.Errorf("Run(%v) code = %d, want 2; stderr=%s", args, code, stderr.String())
		}
	}
}

func TestCatalogHTTPErrorsRedactToken(t *testing.T) {
	t.Setenv("CATALOG_TEST_TOKEN", "catalog-secret-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized catalog-secret-token", http.StatusUnauthorized)
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	code := Run([]string{"catalog", "-admission-url", server.URL, "-token-env", "CATALOG_TEST_TOKEN"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "401 Unauthorized") || !strings.Contains(stderr.String(), "CATALOG_TEST_TOKEN") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "catalog-secret-token") {
		t.Fatalf("stderr leaked token: %q", stderr.String())
	}
	// Token file support.
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("catalog-secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	goodServer, _ := newCatalogTestServer(t, "catalog-secret-token")
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"catalog", "-admission-url", goodServer.URL, "-token-file", tokenFile, "-json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("token-file code = %d, stderr = %s", code, stderr.String())
	}
}
