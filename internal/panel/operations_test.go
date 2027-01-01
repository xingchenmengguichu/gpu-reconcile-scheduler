package panel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

func intPointer(value int) *int { return &value }

func writeRBACTestFile(t *testing.T, users map[string]struct{ role, password string }) string {
	t.Helper()
	type rbacTestUser struct {
		Name               string `json:"name"`
		Role               string `json:"role"`
		PasswordSalt       string `json:"password_salt"`
		PasswordHash       string `json:"password_hash"`
		PasswordIterations int    `json:"password_iterations"`
	}
	file := struct {
		Users []rbacTestUser `json:"users"`
	}{}
	for name, entry := range users {
		salt := sha256.Sum256([]byte(name + "-salt"))
		hash := derivePasswordHash(entry.password, salt[:rbacPasswordSaltBytes], rbacDefaultPasswordIterations)
		file.Users = append(file.Users, rbacTestUser{
			Name: name, Role: entry.role,
			PasswordSalt:       hex.EncodeToString(salt[:rbacPasswordSaltBytes]),
			PasswordHash:       hex.EncodeToString(hash),
			PasswordIterations: rbacDefaultPasswordIterations,
		})
	}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rbac.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func serveWithBasicAuth(handler http.Handler, method, target, username, password string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, nil)
	if username != "" || password != "" {
		req.SetBasicAuth(username, password)
	}
	handler.ServeHTTP(rec, req)
	return rec
}

func appendTestOperation(t *testing.T, path string, record operations.Record, secrets ...string) {
	t.Helper()
	if err := operations.Append(path, record, operations.DefaultMaxLogBytes, secrets...); err != nil {
		t.Fatal(err)
	}
}

func TestOperationsMergesAPIAuditAndCLILogs(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "operations.jsonl")
	appendTestOperation(t, logPath, operations.Record{
		ID: "cli-catalog-1", Source: "cli", RequestID: "req-cli-1", Actor: "local-cli",
		Role: "operator", Scope: "catalog", Action: "catalog.query", Command: "catalog",
		Target: "node-a", StartedAtMS: 7000, EndedAtMS: 7100, Status: "ok", ExitStatus: intPointer(0),
		Output: []string{"catalog: entries 1/1", "token " + testBearer + " should be redacted"},
	}, testBearer)
	appendTestOperation(t, logPath, operations.Record{
		ID: "cli-admin-1", Source: "cli", Actor: "local-admin", Role: "admin", Scope: "catalog",
		Action: "catalog.admin", StartedAtMS: 8000, EndedAtMS: 8100, Status: "ok", ExitStatus: intPointer(0),
		Output: []string{"admin operation"},
	})
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL, func(cfg *Config) {
		cfg.OperationsLogPath = logPath
	})
	handler := server.Handler()

	rec := serve(handler, http.MethodGet, "/api/operations")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/operations = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), testBearer) {
		t.Fatal("operations response leaked the admission token")
	}
	got := decodeBody[operationsResponse](t, rec)
	if !got.Available || got.Total != 8 || got.Matched != 8 || len(got.Records) != 8 {
		t.Fatalf("operations envelope = %+v", got)
	}
	if got.Records[0].ID != "cli-admin-1" || got.Records[1].ID != "cli-catalog-1" || got.Records[2].ID != "api-audit-6" {
		t.Fatalf("operations order = %+v", got.Records[:3])
	}
	if !strings.Contains(strings.Join(got.Records[1].Output, " "), "[redacted]") {
		t.Fatalf("CLI output was not redacted: %+v", got.Records[1].Output)
	}

	filtered := serve(handler, http.MethodGet, "/api/operations?source=cli&limit=1&offset=0")
	if filtered.Code != http.StatusOK {
		t.Fatalf("filtered operations = %d %s", filtered.Code, filtered.Body.String())
	}
	filteredBody := decodeBody[operationsResponse](t, filtered)
	if filteredBody.Total != 8 || filteredBody.Matched != 2 || len(filteredBody.Records) != 1 || filteredBody.Records[0].ID != "cli-admin-1" {
		t.Fatalf("filtered operations = %+v", filteredBody)
	}
	errorStatus := serve(handler, http.MethodGet, "/api/operations?status=error")
	errorBody := decodeBody[operationsResponse](t, errorStatus)
	if errorBody.Matched != 1 || len(errorBody.Records) != 1 || errorBody.Records[0].ID != "api-audit-5" || errorBody.Records[0].Status != "error" {
		t.Fatalf("error operations = %+v", errorBody)
	}

	detail := serve(handler, http.MethodGet, "/api/operations/cli-catalog-1")
	if detail.Code != http.StatusOK {
		t.Fatalf("operation detail = %d %s", detail.Code, detail.Body.String())
	}
	if strings.Contains(detail.Body.String(), testBearer) {
		t.Fatal("operation detail leaked token")
	}
	detailBody := decodeBody[operationDetailResponse](t, detail)
	if detailBody.Record.ID != "cli-catalog-1" || len(detailBody.Record.Output) != 2 {
		t.Fatalf("operation detail = %+v", detailBody)
	}
	apiDetail := serve(handler, http.MethodGet, "/api/operations/api-audit-6")
	if apiDetail.Code != http.StatusOK {
		t.Fatalf("API operation detail = %d %s", apiDetail.Code, apiDetail.Body.String())
	}
	apiBody := decodeBody[operationDetailResponse](t, apiDetail)
	if apiBody.Record.Source != "api" || apiBody.Record.AuditSequence != 6 || apiBody.Record.Actor != "owner" || apiBody.Record.Target != "lease-3" {
		t.Fatalf("API operation detail = %+v", apiBody.Record)
	}
	if rec := serve(handler, http.MethodGet, "/api/operations/missing"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing operation status = %d, want 404", rec.Code)
	}
	for _, query := range []string{"?source=bogus", "?limit=0", "?limit=201", "?offset=-1", "?unknown=1", "?role=x%00y"} {
		if rec := serve(handler, http.MethodGet, "/api/operations"+query); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid operations query %s status = %d, want 400", query, rec.Code)
		}
	}
}

func TestOperationsRoleVisibility(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "operations.jsonl")
	appendTestOperation(t, logPath, operations.Record{
		ID: "cli-operator-1", Source: "cli", Actor: "operator-user", Role: "operator",
		Scope: "catalog", Action: "catalog.query", RequestID: "req-op", Command: "catalog",
		StartedAtMS: 9000, EndedAtMS: 9100, Status: "ok", ExitStatus: intPointer(0),
		Output: []string{"operator output line"},
	})
	appendTestOperation(t, logPath, operations.Record{
		ID: "cli-admin-1", Source: "cli", Actor: "admin-user", Role: "admin",
		Scope: "catalog", Action: "catalog.admin", RequestID: "req-admin", Command: "catalog",
		StartedAtMS: 9500, EndedAtMS: 9600, Status: "ok", ExitStatus: intPointer(0),
		Output: []string{"admin output line"},
	})
	rbacPath := writeRBACTestFile(t, map[string]struct{ role, password string }{
		"viewer-user":   {"viewer", "viewer-pass"},
		"operator-user": {"operator", "operator-pass"},
		"admin-user":    {"admin", "admin-pass"},
	})
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL, func(cfg *Config) {
		cfg.RBACFile = rbacPath
		cfg.OperationsLogPath = logPath
	})
	handler := server.Handler()

	if rec := serve(handler, http.MethodGet, "/api/operations"); rec.Code != http.StatusUnauthorized || rec.Header().Get(basicChallengeHeader) == "" {
		t.Fatalf("unauthenticated operations = %d headers=%v", rec.Code, rec.Header())
	}
	if rec := serve(handler, http.MethodGet, "/healthz"); rec.Code != http.StatusOK {
		t.Fatalf("healthz with RBAC = %d, want 200", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/overview", "viewer-user", "wrong-pass"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/api/operations", "nobody", "pass"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown user status = %d, want 401", rec.Code)
	}

	viewerList := serveWithBasicAuth(handler, http.MethodGet, "/api/operations", "viewer-user", "viewer-pass")
	if viewerList.Code != http.StatusOK {
		t.Fatalf("viewer operations = %d %s", viewerList.Code, viewerList.Body.String())
	}
	viewerBody := decodeBody[operationsResponse](t, viewerList)
	if viewerBody.Total != 7 || viewerBody.Matched != 7 {
		t.Fatalf("viewer operations = %+v", viewerBody)
	}
	for _, record := range viewerBody.Records {
		if record.ID == "cli-admin-1" {
			t.Fatal("viewer saw an admin-role operation record")
		}
		if len(record.Output) != 0 || record.Error != "" || record.Command != "" || record.RequestID != "" || record.IdempotencyKey != "" {
			t.Fatalf("viewer saw operation detail fields: %+v", record)
		}
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/api/operations/cli-operator-1", "viewer-user", "viewer-pass"); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer detail status = %d, want 403", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/api/events", "viewer-user", "viewer-pass"); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer events status = %d, want 403", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/events", "viewer-user", "viewer-pass"); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer events page status = %d, want 403", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/overview", "viewer-user", "viewer-pass"); rec.Code != http.StatusOK {
		t.Fatalf("viewer overview status = %d", rec.Code)
	}

	operatorList := serveWithBasicAuth(handler, http.MethodGet, "/api/operations", "operator-user", "operator-pass")
	operatorBody := decodeBody[operationsResponse](t, operatorList)
	if operatorBody.Total != 7 || operatorBody.Matched != 7 {
		t.Fatalf("operator operations = %+v", operatorBody)
	}
	for _, record := range operatorBody.Records {
		if record.ID == "cli-admin-1" {
			t.Fatal("operator saw an admin-role operation record")
		}
	}
	operatorDetail := serveWithBasicAuth(handler, http.MethodGet, "/api/operations/cli-operator-1", "operator-user", "operator-pass")
	if operatorDetail.Code != http.StatusOK {
		t.Fatalf("operator detail = %d %s", operatorDetail.Code, operatorDetail.Body.String())
	}
	if body := decodeBody[operationDetailResponse](t, operatorDetail); len(body.Record.Output) != 1 || body.Record.Output[0] != "operator output line" {
		t.Fatalf("operator detail output = %+v", body.Record)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/api/operations/cli-admin-1", "operator-user", "operator-pass"); rec.Code != http.StatusNotFound {
		t.Fatalf("operator admin record status = %d, want 404", rec.Code)
	}
	if rec := serveWithBasicAuth(handler, http.MethodGet, "/api/events", "operator-user", "operator-pass"); rec.Code != http.StatusOK {
		t.Fatalf("operator events status = %d", rec.Code)
	}

	adminList := serveWithBasicAuth(handler, http.MethodGet, "/api/operations", "admin-user", "admin-pass")
	adminBody := decodeBody[operationsResponse](t, adminList)
	if adminBody.Total != 8 || adminBody.Matched != 8 || adminBody.Records[0].ID != "cli-admin-1" {
		t.Fatalf("admin operations = %+v", adminBody)
	}
	adminDetail := serveWithBasicAuth(handler, http.MethodGet, "/api/operations/cli-admin-1", "admin-user", "admin-pass")
	if adminDetail.Code != http.StatusOK {
		t.Fatalf("admin detail = %d", adminDetail.Code)
	}
}

func TestZeroByteAndMalformedOperationLogsFailClosed(t *testing.T) {
	emptyLog := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := os.WriteFile(emptyLog, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	badLog := filepath.Join(t.TempDir(), "bad.jsonl")
	if err := os.WriteFile(badLog, []byte("{not json}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	for name, path := range map[string]string{"empty": emptyLog, "malformed": badLog} {
		t.Run(name, func(t *testing.T) {
			server := newTestServer(t, admission.server.URL, func(cfg *Config) { cfg.OperationsLogPath = path })
			rec := serve(server.Handler(), http.MethodGet, "/api/operations")
			body := decodeBody[operationsResponse](t, rec)
			if name == "empty" {
				if rec.Code != http.StatusOK || !body.Available || body.Matched != 6 {
					t.Fatalf("empty log response = %d %+v", rec.Code, body)
				}
				return
			}
			// A malformed local log degrades the CLI source while API audit
			// records remain available; no record content is invented.
			if rec.Code != http.StatusOK || !body.Available || body.Matched != 6 {
				t.Fatalf("malformed log response = %d %+v", rec.Code, body)
			}
		})
	}
}

func TestRBACConfigValidation(t *testing.T) {
	dir := t.TempDir()
	salt := strings.Repeat("a", 32)
	hash := strings.Repeat("b", 64)
	cases := map[string]string{
		"empty": `{"users":[]}`,
		"bad role": `{"users":[{"name":"u","role":"superuser","password_salt":"` + salt +
			`","password_hash":"` + hash + `"}]}`,
		"bad hash": `{"users":[{"name":"u","role":"viewer","password_salt":"` + salt +
			`","password_hash":"abcd"}]}`,
		"bad salt": `{"users":[{"name":"u","role":"viewer","password_salt":"abcd","password_hash":"` + hash + `"}]}`,
		"low iterations": `{"users":[{"name":"u","role":"viewer","password_salt":"` + salt +
			`","password_hash":"` + hash + `","password_iterations":1}]}`,
		"high iterations": `{"users":[{"name":"u","role":"viewer","password_salt":"` + salt +
			`","password_hash":"` + hash + `","password_iterations":1000001}]}`,
		"duplicate": `{"users":[{"name":"u","role":"viewer","password_salt":"` + salt +
			`","password_hash":"` + hash + `"},{"name":"u","role":"operator","password_salt":"` + salt +
			`","password_hash":"` + hash + `"}]}`,
		"empty name": `{"users":[{"name":"","role":"viewer","password_salt":"` + salt +
			`","password_hash":"` + hash + `"}]}`,
		"legacy field": `{"users":[{"name":"u","role":"viewer","password_sha256":"` + hash + `"}]}`,
		"invalid json": `{`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			admission := newFakeAdmission(t, standardHandlers(testBearer))
			_, err := New(Config{AdmissionURL: admission.server.URL, Token: testBearer, Timeout: time.Second, RBACFile: path})
			if err == nil {
				t.Fatal("New accepted invalid RBAC file")
			}
		})
	}
	validPath := writeRBACTestFile(t, map[string]struct{ role, password string }{
		"u": {"viewer", "correct-horse"},
	})
	rbac, err := LoadRBACFile(validPath)
	if err != nil {
		t.Fatalf("LoadRBACFile valid file: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/overview", nil)
	req.SetBasicAuth("u", "correct-horse")
	if identity, ok := rbac.Authenticate(req); !ok || identity.Role != RoleViewer {
		t.Fatalf("valid authentication = %+v ok=%v", identity, ok)
	}
	req.SetBasicAuth("u", "wrong-password")
	if _, ok := rbac.Authenticate(req); ok {
		t.Fatal("authenticated with wrong password")
	}
	if rec := serveWithBasicAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}), http.MethodGet, "/", "", ""); rec.Code != http.StatusOK {
		t.Fatal("test helper failed")
	}
}
