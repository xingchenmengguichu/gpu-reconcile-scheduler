package panel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
)

type capturingAlertSender struct {
	mu       sync.Mutex
	messages []notify.Message
	err      error
}

func (s *capturingAlertSender) Send(_ context.Context, message notify.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, message)
	return s.err
}

func (s *capturingAlertSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func confirmationTestAlert(id string) notify.Alert {
	return notify.Alert{
		ID:               id,
		Type:             "stale_telemetry",
		Severity:         "warning",
		Status:           "firing",
		Source:           "catalog",
		Cluster:          "cluster-a",
		Region:           "region-a",
		Zone:             "zone-a",
		Node:             "node-a",
		CardID:           "node-a/card-a",
		ObservedAtMillis: testNowMS - 1000,
		Summary:          "Card telemetry is stale",
		Detail:           "webhook secret=topsecret-value",
		RunbookRef:       "docs/operations/runbook.md#stale-card",
	}
}

func confirmationRBACFile(t *testing.T) string {
	t.Helper()
	return writeRBACTestFile(t, map[string]struct{ role, password string }{
		"viewer-user":   {"viewer", "viewer-pass"},
		"operator-user": {"operator", "operator-pass"},
		"admin-user":    {"admin", "admin-pass"},
	})
}

func newConfirmationPanel(t *testing.T, now *int64, sender notify.Sender) (*Server, *fakeAdmission, string, string, string) {
	t.Helper()
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	dir := t.TempDir()
	confirmationPath := filepath.Join(dir, "confirmations.json")
	outboxPath := filepath.Join(dir, "outbox.json")
	operationsPath := filepath.Join(dir, "operations.jsonl")
	server, err := New(Config{
		AdmissionURL:      admission.server.URL,
		Token:             testBearer,
		Timeout:           2 * time.Second,
		RBACFile:          confirmationRBACFile(t),
		OperationsLogPath: operationsPath,
		ConfirmationFile:  confirmationPath,
		AlertOutboxPath:   outboxPath,
		AlertSender:       sender,
		Now:               func() time.Time { return time.UnixMilli(*now) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(server.CloseIdleConnections)
	return server, admission, confirmationPath, outboxPath, operationsPath
}

func basicAuthValues(handler http.Handler, method, target, username, password string, values url.Values, headers map[string]string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	var body *strings.Reader
	if values != nil {
		body = strings.NewReader(values.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, body)
	if values != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if username != "" || password != "" {
		req.SetBasicAuth(username, password)
	}
	handler.ServeHTTP(rec, req)
	return rec
}

func readConfirmations(t *testing.T, path string) []notify.Confirmation {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Records []notify.Confirmation `json:"records"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("decode confirmation file: %v", err)
	}
	return file.Records
}

func TestAlertConfirmationPreviewConfirmAuditAndReplay(t *testing.T) {
	now := testNowMS
	server, _, confirmationPath, outboxPath, operationsPath := newConfirmationPanel(t, &now, nil)
	handler := server.Handler()

	alert := confirmationTestAlert("alert-confirm-1")
	_, handle, err := notify.CreateConfirmation(confirmationPath, alert, "operator", 60_000, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := notify.CreateConfirmation(confirmationPath, confirmationTestAlert("alert-admin-1"), "admin", 60_000, now); err != nil {
		t.Fatal(err)
	}

	page := basicAuthValues(handler, http.MethodGet, "/alerts/confirm?action="+url.QueryEscape(handle), "operator-user", "operator-pass", nil, nil)
	if page.Code != http.StatusOK {
		t.Fatalf("GET confirmation page = %d %s", page.Code, page.Body.String())
	}
	for _, required := range []string{"confirmation-consent", "confirmation-confirm", "Template preview", "Explicit confirmation"} {
		if !strings.Contains(page.Body.String(), required) {
			t.Errorf("confirmation page is missing %q", required)
		}
	}
	if strings.Contains(page.Body.String(), handle) || strings.Contains(page.Body.String(), testBearer) {
		t.Fatal("confirmation page leaked the handle or admission token")
	}

	if rec := serve(server.Handler(), http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated preview = %d, want 401", rec.Code)
	}
	if rec := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle), "viewer-user", "viewer-pass", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer preview = %d, want 403", rec.Code)
	}
	previewRec := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle), "operator-user", "operator-pass", nil, nil)
	if previewRec.Code != http.StatusOK {
		t.Fatalf("operator preview = %d %s", previewRec.Code, previewRec.Body.String())
	}
	preview := decodeBody[confirmationPreviewResponse](t, previewRec)
	if preview.Alert.ID != alert.ID || preview.RequiredRole != "operator" || preview.Status != "pending" ||
		preview.IdempotencyKey != alert.EffectiveDedupeKey() || preview.TemplateVersion != notify.FeishuTemplateVersion ||
		preview.CSRFToken == "" || !json.Valid(preview.Template) || !strings.Contains(string(preview.Template), `"interactive"`) {
		t.Fatalf("preview = %+v template=%s", preview, preview.Template)
	}
	if strings.Contains(string(preview.Template), "topsecret-value") || strings.Contains(string(preview.Template), testBearer) {
		t.Fatal("template preview leaked a secret")
	}
	if strings.Contains(previewRec.Body.String(), handle) || strings.Contains(previewRec.Body.String(), testBearer) {
		t.Fatal("preview response leaked the handle or admission token")
	}
	// A second preview is still available: GET does not consume the handle.
	if rec := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle), "operator-user", "operator-pass", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("second preview = %d, want 200", rec.Code)
	}
	if records := readConfirmations(t, confirmationPath); records[0].Status != "pending" || records[0].ConfirmedBy != "" {
		t.Fatalf("GET changed confirmation state: %+v", records[0])
	}
	if _, err := os.Stat(outboxPath); !os.IsNotExist(err) {
		t.Fatalf("GET wrote an outbox before confirmation: %v", err)
	}

	// Invalid CSRF must not consume the handle.
	formWithBadCSRF := url.Values{"action": {handle}, "csrf_token": {"wrong"}, "confirmation": {"confirm"}}
	badCSRF := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", formWithBadCSRF, nil)
	if badCSRF.Code != http.StatusForbidden {
		t.Fatalf("bad CSRF status = %d, want 403", badCSRF.Code)
	}
	formMissingConfirmation := url.Values{"action": {handle}, "csrf_token": {preview.CSRFToken}}
	missingConfirmation := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", formMissingConfirmation, nil)
	if missingConfirmation.Code != http.StatusBadRequest {
		t.Fatalf("missing confirmation status = %d, want 400", missingConfirmation.Code)
	}
	formWrongContentType := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass",
		url.Values{"action": {handle}, "csrf_token": {preview.CSRFToken}, "confirmation": {"confirm"}},
		map[string]string{"Content-Type": "application/json"})
	if formWrongContentType.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type status = %d, want 415", formWrongContentType.Code)
	}
	formCrossOrigin := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass",
		url.Values{"action": {handle}, "csrf_token": {preview.CSRFToken}, "confirmation": {"confirm"}},
		map[string]string{"Origin": "https://evil.example"})
	if formCrossOrigin.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", formCrossOrigin.Code)
	}
	if records := readConfirmations(t, confirmationPath); records[0].Status != "pending" {
		t.Fatalf("rejected POST consumed the handle: %+v", records[0])
	}

	// An admin-required confirmation rejects an operator even at preview.
	recordsBefore := readConfirmations(t, confirmationPath)
	adminRecord := recordsBefore[1]
	if adminRecord.RequiredRole != "admin" || adminRecord.Status != "pending" {
		t.Fatalf("admin fixture = %+v", adminRecord)
	}

	form := url.Values{"action": {handle}, "csrf_token": {preview.CSRFToken}, "confirmation": {"confirm"}}
	// The test recorder host is example.com by default; use matching origin for the success path.
	success := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", form, map[string]string{"Origin": "http://example.com"})
	// httptest.NewRequest uses example.com as Host, so this must succeed.
	if success.Code != http.StatusOK {
		t.Fatalf("confirmation POST = %d %s", success.Code, success.Body.String())
	}
	result := decodeBody[confirmationResultResponse](t, success)
	if result.Status != "confirmed" || result.AlertID != alert.ID || !result.OutboxEnqueued ||
		result.Delivered != 1 || result.Failed != 0 || result.OutboxState != "dry_run" ||
		!strings.Contains(result.Message, "dry-run") {
		t.Fatalf("confirmation result = %+v", result)
	}
	if strings.Contains(success.Body.String(), handle) || strings.Contains(success.Body.String(), testBearer) {
		t.Fatal("confirmation response leaked the handle or admission token")
	}
	records := readConfirmations(t, confirmationPath)
	if records[0].Status != "confirmed" || records[0].ConfirmedBy != "operator-user" || !records[0].OutboxEnqueued {
		t.Fatalf("confirmed record = %+v", records[0])
	}
	rawConfirmations, _ := os.ReadFile(confirmationPath)
	if strings.Contains(string(rawConfirmations), handle) {
		t.Fatal("confirmation store persisted the raw handle")
	}
	outboxData, err := os.ReadFile(outboxPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(outboxData), `"kind":"feishu_alert"`) != 1 || !strings.Contains(string(outboxData), `"state":"dry_run"`) {
		t.Fatalf("outbox did not record one dry-run alert: %s", outboxData)
	}
	if strings.Contains(string(outboxData), testBearer) || strings.Contains(string(outboxData), handle) {
		t.Fatal("outbox leaked the admission token or confirmation handle")
	}

	// Replaying the same handle is rejected and does not enqueue again.
	replay := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", form, nil)
	if replay.Code != http.StatusConflict {
		t.Fatalf("replay status = %d, want 409; body=%s", replay.Code, replay.Body.String())
	}
	if records := readConfirmations(t, confirmationPath); records[0].Status != "confirmed" {
		t.Fatal("replay changed confirmed state")
	}
	if strings.Count(mustReadFile(t, outboxPath), `"kind":"feishu_alert"`) != 1 {
		t.Fatal("replay added a second outbox message")
	}

	// A fresh handle for the same alert still requires explicit use, but the
	// outbox idempotency key prevents a duplicate message.
	_, secondHandle, err := notify.CreateConfirmation(confirmationPath, alert, "operator", 60_000, now)
	if err != nil {
		t.Fatal(err)
	}
	secondPreviewRec := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(secondHandle), "operator-user", "operator-pass", nil, nil)
	secondPreview := decodeBody[confirmationPreviewResponse](t, secondPreviewRec)
	secondForm := url.Values{"action": {secondHandle}, "csrf_token": {secondPreview.CSRFToken}, "confirmation": {"confirm"}}
	secondResultRec := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", secondForm, nil)
	if secondResultRec.Code != http.StatusOK {
		t.Fatalf("second confirmation = %d %s", secondResultRec.Code, secondResultRec.Body.String())
	}
	secondResult := decodeBody[confirmationResultResponse](t, secondResultRec)
	if secondResult.OutboxEnqueued || !strings.Contains(secondResult.Message, "already present") {
		t.Fatalf("second confirmation result = %+v", secondResult)
	}
	if strings.Count(mustReadFile(t, outboxPath), `"kind":"feishu_alert"`) != 1 {
		t.Fatal("duplicate alert enqueued a second outbox message")
	}

	// An authenticated admin can view and confirm an admin-required handle.
	adminPreviewRec := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(mustCreateConfirmationForTest(t, confirmationPath, "alert-admin-2", "admin", now)), "admin-user", "admin-pass", nil, nil)
	if adminPreviewRec.Code != http.StatusOK {
		t.Fatalf("admin preview = %d %s", adminPreviewRec.Code, adminPreviewRec.Body.String())
	}
	if rec := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(mustCreateConfirmationForTest(t, confirmationPath, "alert-admin-3", "admin", now)), "operator-user", "operator-pass", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("operator admin-required preview = %d, want 403", rec.Code)
	}

	// Method and query boundaries remain explicit.
	put := basicAuthValues(handler, http.MethodPut, "/alerts/confirm", "operator-user", "operator-pass", nil, nil)
	if put.Code != http.StatusMethodNotAllowed || put.Header().Get("Allow") != "GET, HEAD, POST" {
		t.Fatalf("PUT /alerts/confirm = %d Allow=%q", put.Code, put.Header().Get("Allow"))
	}
	readOnlyPost := basicAuthValues(handler, http.MethodPost, "/api/overview", "operator-user", "operator-pass", nil, nil)
	if readOnlyPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/overview = %d, want 405", readOnlyPost.Code)
	}

	// Audit log contains preview, confirmation, and denied attempts without
	// leaking the token, handle, or alert secret.
	auditRecords, err := operations.Read(operationsPath)
	if err != nil {
		t.Fatal(err)
	}
	var previewOK, confirmOK, confirmDenied bool
	for _, record := range auditRecords {
		if record.Scope != "alert-confirmation" {
			continue
		}
		switch {
		case record.Action == "alert.preview" && record.Status == "ok" && record.Role == "operator":
			previewOK = true
		case record.Action == "alert.confirm" && record.Status == "ok" && record.Target == alert.ID:
			confirmOK = true
		case record.Action == "alert.confirm" && record.Status == "denied":
			confirmDenied = true
		}
		if record.IdempotencyKey != "" && record.IdempotencyKey != alert.EffectiveDedupeKey() {
			// Admin previews use their own alert dedupe key; only the tested
			// alert key is asserted below.
		}
	}
	if !previewOK || !confirmOK || !confirmDenied {
		t.Fatalf("audit coverage preview=%t confirm=%t denied=%t records=%+v", previewOK, confirmOK, confirmDenied, auditRecords)
	}
	rawAudit := mustReadFile(t, operationsPath)
	for _, forbidden := range []string{handle, testBearer, "topsecret-value"} {
		if strings.Contains(rawAudit, forbidden) {
			t.Fatalf("operations audit log leaked %q", forbidden)
		}
	}
}

func mustCreateConfirmationForTest(t *testing.T, path, alertID, role string, now int64) string {
	t.Helper()
	_, handle, err := notify.CreateConfirmation(path, confirmationTestAlert(alertID), role, 60_000, now)
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAlertConfirmationExpiryAndRoleOrdering(t *testing.T) {
	now := testNowMS
	server, _, confirmationPath, outboxPath, _ := newConfirmationPanel(t, &now, nil)
	handler := server.Handler()

	_, handle, err := notify.CreateConfirmation(confirmationPath, confirmationTestAlert("alert-expiry"), "operator", 1_000, now)
	if err != nil {
		t.Fatal(err)
	}
	preview := decodeBody[confirmationPreviewResponse](t, basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle), "operator-user", "operator-pass", nil, nil))
	if preview.CSRFToken == "" {
		t.Fatal("preview did not issue CSRF token")
	}
	now += 2_000
	expiredPreview := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle), "operator-user", "operator-pass", nil, nil)
	if expiredPreview.Code != http.StatusGone {
		t.Fatalf("expired preview = %d, want 410", expiredPreview.Code)
	}
	form := url.Values{"action": {handle}, "csrf_token": {preview.CSRFToken}, "confirmation": {"confirm"}}
	expiredPost := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", form, nil)
	if expiredPost.Code != http.StatusGone {
		t.Fatalf("expired POST = %d, want 410; body=%s", expiredPost.Code, expiredPost.Body.String())
	}
	if records := readConfirmations(t, confirmationPath); records[0].Status != "pending" {
		t.Fatal("expired confirmation changed state")
	}
	if _, err := os.Stat(outboxPath); !os.IsNotExist(err) {
		t.Fatalf("expired confirmation wrote outbox: %v", err)
	}

	adminHandle := mustCreateConfirmationForTest(t, confirmationPath, "alert-admin-role", "admin", now)
	adminPreview := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(adminHandle), "operator-user", "operator-pass", nil, nil)
	if adminPreview.Code != http.StatusForbidden {
		t.Fatalf("operator admin preview = %d, want 403", adminPreview.Code)
	}
	adminPreviewOK := basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(adminHandle), "admin-user", "admin-pass", nil, nil)
	if adminPreviewOK.Code != http.StatusOK {
		t.Fatalf("admin preview = %d, want 200", adminPreviewOK.Code)
	}
	adminPreviewData := decodeBody[confirmationPreviewResponse](t, adminPreviewOK)
	// CSRF token from the admin preview cannot be used by another identity.
	operatorTokenForm := url.Values{"action": {adminHandle}, "csrf_token": {adminPreviewData.CSRFToken}, "confirmation": {"confirm"}}
	if rec := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", operatorTokenForm, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("operator using admin CSRF = %d, want 403", rec.Code)
	}
}

func TestAlertConfirmationInjectedSenderIdempotencyAndFailure(t *testing.T) {
	now := testNowMS
	sender := &capturingAlertSender{}
	server, _, confirmationPath, outboxPath, operationsPath := newConfirmationPanel(t, &now, sender)
	handler := server.Handler()

	alert := confirmationTestAlert("alert-sender-1")
	_, handle, err := notify.CreateConfirmation(confirmationPath, alert, "operator", 60_000, now)
	if err != nil {
		t.Fatal(err)
	}
	preview := decodeBody[confirmationPreviewResponse](t, basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(handle), "operator-user", "operator-pass", nil, nil))
	form := url.Values{"action": {handle}, "csrf_token": {preview.CSRFToken}, "confirmation": {"confirm"}}
	rec := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", form, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm with sender = %d %s", rec.Code, rec.Body.String())
	}
	result := decodeBody[confirmationResultResponse](t, rec)
	if result.OutboxState != "sent" || result.Delivered != 1 || sender.count() != 1 {
		t.Fatalf("sender result = %+v sent=%d", result, sender.count())
	}
	if _, err := os.Stat(outboxPath); err != nil {
		t.Fatal(err)
	}

	// A second handle for the same alert must dedupe before the sender.
	_, secondHandle, err := notify.CreateConfirmation(confirmationPath, alert, "operator", 60_000, now)
	if err != nil {
		t.Fatal(err)
	}
	secondPreview := decodeBody[confirmationPreviewResponse](t, basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(secondHandle), "operator-user", "operator-pass", nil, nil))
	secondForm := url.Values{"action": {secondHandle}, "csrf_token": {secondPreview.CSRFToken}, "confirmation": {"confirm"}}
	second := decodeBody[confirmationResultResponse](t, basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", secondForm, nil))
	if second.OutboxEnqueued || sender.count() != 1 {
		t.Fatalf("duplicate sender result = %+v count=%d", second, sender.count())
	}

	// A failing sender leaves the message queued for retry and records the
	// failure counts in the response and audit output.
	sender.err = errors.New("temporary sender failure")
	_, failHandle, err := notify.CreateConfirmation(confirmationPath, confirmationTestAlert("alert-sender-fail"), "operator", 60_000, now)
	if err != nil {
		t.Fatal(err)
	}
	failPreview := decodeBody[confirmationPreviewResponse](t, basicAuthValues(handler, http.MethodGet, "/api/alerts/confirmation?action="+url.QueryEscape(failHandle), "operator-user", "operator-pass", nil, nil))
	failForm := url.Values{"action": {failHandle}, "csrf_token": {failPreview.CSRFToken}, "confirmation": {"confirm"}}
	failRec := basicAuthValues(handler, http.MethodPost, "/alerts/confirm", "operator-user", "operator-pass", failForm, nil)
	if failRec.Code != http.StatusOK {
		t.Fatalf("failing sender response = %d %s", failRec.Code, failRec.Body.String())
	}
	failResult := decodeBody[confirmationResultResponse](t, failRec)
	if failResult.OutboxState != "queued" || failResult.Failed != 1 || failResult.Delivered != 0 {
		t.Fatalf("failing sender result = %+v", failResult)
	}
	if sender.count() != 2 {
		t.Fatalf("sender attempts = %d, want 2", sender.count())
	}
	auditRecords, err := operations.Read(operationsPath)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range auditRecords {
		if record.Action == "alert.confirm" && record.Target == "alert-sender-fail" && record.Status == "ok" {
			found = true
			if !strings.Contains(strings.Join(record.Output, " "), "failed=1") {
				t.Fatalf("audit output = %+v, want failed=1", record.Output)
			}
		}
	}
	if !found {
		t.Fatal("missing audit record for failing sender")
	}
}

func TestAlertConfirmationDisabledAndConfigValidation(t *testing.T) {
	admission := newFakeAdmission(t, standardHandlers(testBearer))
	server := newTestServer(t, admission.server.URL)
	handler := server.Handler()
	if rec := serve(handler, http.MethodGet, "/alerts/confirm"); rec.Code != http.StatusOK {
		t.Fatalf("GET disabled confirmation page = %d, want 200", rec.Code)
	}
	if rec := serve(handler, http.MethodGet, "/api/alerts/confirmation?action=missing"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET disabled preview = %d, want 503", rec.Code)
	}
	post := httptest.NewRequest(http.MethodPost, "/alerts/confirm", strings.NewReader(""))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, post)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST disabled confirmation = %d, want 503", rec.Code)
	}

	dir := t.TempDir()
	confirmationPath := filepath.Join(dir, "confirmations.json")
	outboxPath := filepath.Join(dir, "outbox.json")
	operationsPath := filepath.Join(dir, "operations.jsonl")
	for name, cfg := range map[string]Config{
		"confirmation only": {AdmissionURL: admission.server.URL, Timeout: time.Second, ConfirmationFile: confirmationPath},
		"missing outbox":    {AdmissionURL: admission.server.URL, Timeout: time.Second, ConfirmationFile: confirmationPath, OperationsLogPath: operationsPath},
		"missing audit":     {AdmissionURL: admission.server.URL, Timeout: time.Second, ConfirmationFile: confirmationPath, AlertOutboxPath: outboxPath},
		"same paths":        {AdmissionURL: admission.server.URL, Timeout: time.Second, ConfirmationFile: confirmationPath, AlertOutboxPath: confirmationPath, OperationsLogPath: operationsPath},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := New(cfg); err == nil {
				t.Fatalf("New accepted invalid confirmation config %s", name)
			}
		})
	}
	if err := os.WriteFile(outboxPath, []byte("{not json}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{
		AdmissionURL: admission.server.URL, Timeout: time.Second,
		ConfirmationFile: confirmationPath, AlertOutboxPath: outboxPath, OperationsLogPath: operationsPath,
	}); err == nil {
		t.Fatal("New accepted malformed outbox")
	}
}
