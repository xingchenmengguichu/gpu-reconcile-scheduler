package panel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/notify"
)

const (
	maxConfirmationBodyBytes = 8 << 10
	maxConfirmationHandleLen = 128
	confirmationActionValue  = "confirm"
)

type confirmationPreviewResponse struct {
	Alert           notify.Alert    `json:"alert"`
	RequiredRole    string          `json:"required_role"`
	IdempotencyKey  string          `json:"idempotency_key"`
	TemplateVersion string          `json:"template_version"`
	CreatedAtMillis int64           `json:"created_at_millis"`
	ExpiresAtMillis int64           `json:"expires_at_millis"`
	RemainingMillis int64           `json:"remaining_millis"`
	Status          string          `json:"status"`
	Template        json.RawMessage `json:"template"`
	CSRFToken       string          `json:"csrf_token"`
}

type confirmationResultResponse struct {
	Status         string `json:"status"`
	AlertID        string `json:"alert_id"`
	IdempotencyKey string `json:"idempotency_key"`
	OutboxEnqueued bool   `json:"outbox_enqueued"`
	Delivered      int    `json:"delivered"`
	Failed         int    `json:"failed"`
	OutboxState    string `json:"outbox_state"`
	Message        string `json:"message"`
}

func (s *Server) confirmationEnabled() bool {
	return s.confirmationFile != "" && s.alertOutbox != nil && len(s.alertCSRFKey) > 0
}

func (s *Server) identityRole(identity Identity) Role {
	if identity.Legacy {
		return RoleOperator
	}
	if identity.Role == "" {
		return RoleViewer
	}
	return identity.Role
}

func panelRoleRank(role Role) int {
	switch role {
	case RoleViewer:
		return 1
	case RoleOperator:
		return 2
	case RoleAdmin:
		return 3
	default:
		return 0
	}
}

func roleLabelForRank(role Role) string {
	switch role {
	case RoleViewer, RoleOperator, RoleAdmin:
		return string(role)
	default:
		return "operator"
	}
}

func (s *Server) issueAlertCSRF(handle string, identity Identity) string {
	mac := hmac.New(sha256.New, s.alertCSRFKey)
	mac.Write([]byte("panel-alert-confirm-v1\n"))
	mac.Write([]byte(handle))
	mac.Write([]byte("\n"))
	mac.Write([]byte(identity.Name))
	mac.Write([]byte("\n"))
	mac.Write([]byte(string(s.identityRole(identity))))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) verifyAlertCSRF(handle, token string, identity Identity) bool {
	if token == "" {
		return false
	}
	expected := s.issueAlertCSRF(handle, identity)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(token)) == 1
}

func validConfirmationHandle(handle string) bool {
	if handle == "" || len(handle) > maxConfirmationHandleLen {
		return false
	}
	return !strings.ContainsAny(handle, "\x00\r\n\t ")
}

func confirmationErrorResponse(err error) (int, string, string) {
	switch {
	case errors.Is(err, notify.ErrConfirmationNotFound):
		return http.StatusNotFound, "confirmation_not_found", "confirmation handle was not found"
	case errors.Is(err, notify.ErrConfirmationExpired):
		return http.StatusGone, "confirmation_expired", "confirmation handle has expired"
	case errors.Is(err, notify.ErrConfirmationUsed):
		return http.StatusConflict, "confirmation_used", "confirmation handle was already used"
	case errors.Is(err, notify.ErrConfirmationRole):
		return http.StatusForbidden, "confirmation_forbidden", "the authenticated role cannot confirm this alert"
	default:
		return http.StatusServiceUnavailable, "confirmation_unavailable", "the confirmation store is unavailable"
	}
}

func (s *Server) sanitizeAlert(alert notify.Alert) notify.Alert {
	alert.ID = s.redact(alert.ID)
	alert.Type = s.redact(alert.Type)
	alert.Severity = s.redact(alert.Severity)
	alert.Status = s.redact(alert.Status)
	alert.DedupeKey = s.redact(alert.DedupeKey)
	alert.Source = s.redact(alert.Source)
	alert.Cluster = s.redact(alert.Cluster)
	alert.Region = s.redact(alert.Region)
	alert.Zone = s.redact(alert.Zone)
	alert.Node = s.redact(alert.Node)
	alert.CardID = s.redact(alert.CardID)
	alert.LeaseID = s.redact(alert.LeaseID)
	alert.TemplateVersion = s.redact(alert.TemplateVersion)
	alert.Summary = s.redact(alert.Summary)
	alert.Detail = s.redact(alert.Detail)
	alert.RunbookRef = s.redact(alert.RunbookRef)
	return alert
}

func (s *Server) auditAlertOperation(r *http.Request, identity Identity, action, target, idempotencyKey, status string, output []string, errText string) error {
	return s.auditScopedOperation(r, identity, "alert-confirmation", action, target, idempotencyKey, status, output, errText)
}

// auditScopedOperation appends one panel operation record. Record identifiers
// keep the historical alert prefix and use the scope for newer surfaces.
func (s *Server) auditScopedOperation(r *http.Request, identity Identity, scope, action, target, idempotencyKey, status string, output []string, errText string) error {
	if s.operationsLogPath == "" {
		return errors.New("operations log is not configured")
	}
	nowMillis := s.nowMillis()
	if nowMillis <= 0 {
		nowMillis = 1
	}
	sequence := atomic.AddUint64(&s.auditSequence, 1)
	recordID := fmt.Sprintf("panel-%s-%d-%d", scope, nowMillis, sequence)
	if scope == "alert-confirmation" {
		recordID = fmt.Sprintf("panel-alert-%d-%d", nowMillis, sequence)
	}
	if target == "" {
		target = scope
		if scope == "alert-confirmation" {
			target = "confirmation"
		}
	}
	record := operations.Record{
		ID:             recordID,
		Source:         "api",
		RequestID:      fmt.Sprintf("panel-request-%d-%d", nowMillis, sequence),
		IdempotencyKey: idempotencyKey,
		Actor:          identity.Name,
		Role:           roleLabel(identity),
		Scope:          scope,
		Action:         action,
		Command:        "panel",
		Target:         target,
		StartedAtMS:    nowMillis,
		EndedAtMS:      nowMillis,
		Status:         status,
		Output:         output,
		Error:          errText,
	}
	if r != nil && r.Header != nil {
		if value := strings.TrimSpace(r.Header.Get("X-Request-Id")); value != "" && len(value) <= 128 && !strings.ContainsAny(value, "\x00\r\n") {
			record.RequestID = s.redact(value)
		}
	}
	return operations.Append(s.operationsLogPath, record, operations.DefaultMaxLogBytes, s.token)
}

func (s *Server) rejectAlertConfirmation(w http.ResponseWriter, r *http.Request, identity Identity, action string, statusCode int, code, message string) {
	_ = s.auditAlertOperation(r, identity, action, "confirmation", "", "denied", nil, message)
	writeJSONError(w, r, statusCode, code, message)
}

func (s *Server) handleAlertConfirmationPreview(w http.ResponseWriter, r *http.Request) {
	values, err := parseQuery(r, "action")
	if err != nil {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	handle := strings.TrimSpace(queryValue(values, "action"))
	if !validConfirmationHandle(handle) {
		writeJSONError(w, r, http.StatusBadRequest, "invalid_action", "action must be a non-empty confirmation handle")
		return
	}
	identity := requestIdentity(r)
	if !s.confirmationEnabled() {
		writeJSONError(w, r, http.StatusServiceUnavailable, "confirmation_unavailable", "alert confirmation is not enabled on this panel")
		return
	}
	preview, err := notify.PreviewConfirmationDetails(s.confirmationFile, handle, s.nowMillis())
	if err != nil {
		status, code, message := confirmationErrorResponse(err)
		s.rejectAlertConfirmation(w, r, identity, "alert.preview", status, code, message)
		return
	}
	if panelRoleRank(s.identityRole(identity)) < panelRoleRank(Role(preview.RequiredRole)) {
		s.rejectAlertConfirmation(w, r, identity, "alert.preview", http.StatusForbidden, "confirmation_forbidden", "the authenticated role cannot view this alert confirmation")
		return
	}
	sanitized := s.sanitizeAlert(preview.Alert)
	card, err := notify.RenderFeishuCard(sanitized)
	if err != nil || !json.Valid(card) {
		s.rejectAlertConfirmation(w, r, identity, "alert.preview", http.StatusInternalServerError, "template_error", "the alert template could not be rendered")
		return
	}
	nowMillis := s.nowMillis()
	remaining := preview.ExpiresAtMillis - nowMillis
	if remaining < 0 {
		remaining = 0
	}
	response := confirmationPreviewResponse{
		Alert:           sanitized,
		RequiredRole:    preview.RequiredRole,
		IdempotencyKey:  preview.IdempotencyKey,
		TemplateVersion: sanitized.TemplateVersion,
		CreatedAtMillis: preview.CreatedAtMillis,
		ExpiresAtMillis: preview.ExpiresAtMillis,
		RemainingMillis: remaining,
		Status:          preview.Status,
		Template:        json.RawMessage(card),
		CSRFToken:       s.issueAlertCSRF(handle, identity),
	}
	if err := s.auditAlertOperation(r, identity, "alert.preview", sanitized.ID, preview.IdempotencyKey, "ok",
		[]string{
			"required_role=" + preview.RequiredRole,
			"template_version=" + sanitized.TemplateVersion,
			"remaining_millis=" + strconv.FormatInt(remaining, 10),
		}, ""); err != nil {
		writeJSONError(w, r, http.StatusServiceUnavailable, "audit_unavailable", "the operation audit log is unavailable")
		return
	}
	writeJSON(w, r, http.StatusOK, response)
}

func requestSameOrigin(r *http.Request) bool {
	if r == nil {
		return false
	}
	if site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site != "" &&
		site != "same-origin" && site != "none" {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func singlePostValue(values url.Values, name string) (string, bool) {
	entries, ok := values[name]
	if !ok || len(entries) != 1 {
		return "", false
	}
	return entries[0], true
}

func (s *Server) handleAlertConfirmationPost(w http.ResponseWriter, r *http.Request, identity Identity) {
	if !s.confirmationEnabled() {
		writeJSONError(w, r, http.StatusServiceUnavailable, "confirmation_unavailable", "alert confirmation is not enabled on this panel")
		return
	}
	if s.confirmationLimiter != nil {
		allowed, retryAfter := s.confirmationLimiter.allow(confirmationRateLimitKey(identity, r), s.now())
		if !allowed {
			w.Header().Set("Retry-After", formatRetryAfter(retryAfter))
			s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusTooManyRequests, "rate_limited", "too many alert confirmation requests; retry later")
			return
		}
	}
	if !requestSameOrigin(r) {
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusForbidden, "cross_origin_rejected", "cross-origin confirmation requests are rejected")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusUnsupportedMediaType, "invalid_content_type", "confirmation requests must use application/x-www-form-urlencoded")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxConfirmationBodyBytes)
	if err := r.ParseForm(); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusRequestEntityTooLarge, "form_too_large", "confirmation form is too large")
			return
		}
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusBadRequest, "invalid_form", "confirmation form could not be decoded")
		return
	}
	if len(r.PostForm) != 3 {
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusBadRequest, "invalid_form", "confirmation form must contain action, csrf_token, and confirmation")
		return
	}
	for name := range r.PostForm {
		switch name {
		case "action", "csrf_token", "confirmation":
		default:
			s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusBadRequest, "invalid_form", "confirmation form contains an unknown field")
			return
		}
	}
	handle, ok := singlePostValue(r.PostForm, "action")
	handle = strings.TrimSpace(handle)
	if !ok || !validConfirmationHandle(handle) {
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusBadRequest, "invalid_action", "action must be a non-empty confirmation handle")
		return
	}
	csrfToken, ok := singlePostValue(r.PostForm, "csrf_token")
	if !ok || !s.verifyAlertCSRF(handle, strings.TrimSpace(csrfToken), identity) {
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusForbidden, "invalid_csrf", "confirmation CSRF token is missing or invalid")
		return
	}
	confirmationValue, ok := singlePostValue(r.PostForm, "confirmation")
	if !ok || strings.TrimSpace(confirmationValue) != confirmationActionValue {
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusBadRequest, "confirmation_required", "explicit confirmation is required")
		return
	}
	nowMillis := s.nowMillis()
	preview, err := notify.PreviewConfirmationDetails(s.confirmationFile, handle, nowMillis)
	if err != nil {
		status, code, message := confirmationErrorResponse(err)
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", status, code, message)
		return
	}
	if panelRoleRank(s.identityRole(identity)) < panelRoleRank(Role(preview.RequiredRole)) {
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", http.StatusForbidden, "confirmation_forbidden", "the authenticated role cannot confirm this alert")
		return
	}
	confirmed, err := notify.ConfirmAlert(
		s.confirmationFile,
		handle,
		identity.Name,
		roleLabelForRank(s.identityRole(identity)),
		nowMillis,
		s.alertOutbox,
	)
	if err != nil {
		status, code, message := confirmationErrorResponse(err)
		s.rejectAlertConfirmation(w, r, identity, "alert.confirm", status, code, message)
		return
	}
	flushCtx, cancel := context.WithTimeout(r.Context(), s.timeout)
	delivered, failed, flushErr := s.alertOutbox.FlushSafe(flushCtx)
	cancel()
	if flushErr != nil {
		_ = s.auditAlertOperation(r, identity, "alert.confirm", confirmed.Alert.ID, confirmed.IdempotencyKey, "error", nil, "outbox flush failed")
		writeJSONError(w, r, http.StatusInternalServerError, "outbox_error", "the alert was queued but the local outbox could not be flushed")
		return
	}
	outboxState := ""
	for _, message := range s.alertOutbox.Messages() {
		if message.ID == confirmed.IdempotencyKey {
			outboxState = message.State
			break
		}
	}
	messageText := "Alert confirmation recorded."
	switch {
	case !confirmed.OutboxEnqueued && outboxState != "":
		messageText = "Alert was already present in the local outbox; no duplicate was enqueued."
	case outboxState == "dry_run":
		messageText = "Alert queued in the local outbox with the dry-run sender; no network delivery was attempted."
	case outboxState == "sent":
		messageText = "Alert delivered through the configured local outbox sender."
	case outboxState == "queued" && failed > 0:
		messageText = "Alert queued in the local outbox for retry after a failed delivery attempt."
	case outboxState == "failed":
		messageText = "Alert reached the terminal failed outbox state."
	}
	output := []string{
		"required_role=" + preview.RequiredRole,
		"template_version=" + confirmed.Alert.TemplateVersion,
		"outbox_enqueued=" + strconv.FormatBool(confirmed.OutboxEnqueued),
		"outbox_state=" + outboxState,
		"delivered=" + strconv.Itoa(delivered),
		"failed=" + strconv.Itoa(failed),
	}
	if err := s.auditAlertOperation(r, identity, "alert.confirm", confirmed.Alert.ID, confirmed.IdempotencyKey, "ok", output, ""); err != nil {
		writeJSONError(w, r, http.StatusInternalServerError, "audit_unavailable", "the alert was confirmed but the operation audit record could not be appended")
		return
	}
	writeJSON(w, r, http.StatusOK, confirmationResultResponse{
		Status:         "confirmed",
		AlertID:        confirmed.Alert.ID,
		IdempotencyKey: confirmed.IdempotencyKey,
		OutboxEnqueued: confirmed.OutboxEnqueued,
		Delivered:      delivered,
		Failed:         failed,
		OutboxState:    outboxState,
		Message:        messageText,
	})
}
