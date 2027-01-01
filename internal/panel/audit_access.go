package panel

import (
	"fmt"
	"net/http"
	"strconv"
	"sync/atomic"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

// statusRecorder captures the final response status for access auditing
// without changing the response body or headers.
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(statusCode int) {
	if r.wrote {
		return
	}
	r.status = statusCode
	r.wrote = true
	r.ResponseWriter.WriteHeader(statusCode)
}

func (r *statusRecorder) Write(data []byte) (int, error) {
	if !r.wrote {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(data)
}

func shouldAuditPanelAccess(path string) bool {
	switch path {
	case "/healthz", "/static/app.js", "/static/style.css":
		return false
	default:
		return true
	}
}

func accessAuditStatus(statusCode int) string {
	switch {
	case statusCode >= 200 && statusCode < 400:
		return "ok"
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return "denied"
	default:
		return "error"
	}
}

// appendAccessAudit records one authenticated page/API access or denied
// authorization attempt. It records the path only (never query parameters such
// as an alert action handle), has no request or alert payload, and is
// best-effort so an audit sink failure cannot change an already-written
// read-only response. Sensitive confirmation actions are also recorded in the
// operations log by alert_confirm.go.
func (s *Server) appendAccessAudit(r *http.Request, identity Identity, path string, statusCode int) {
	if s.accessAuditLogPath == "" {
		return
	}
	nowMillis := s.nowMillis()
	if nowMillis <= 0 {
		nowMillis = 1
	}
	sequence := atomic.AddUint64(&s.auditSequence, 1)
	target := s.redact(sanitizeDetail(path, 240))
	if target == "" {
		target = "/"
	}
	record := operations.Record{
		ID:          fmt.Sprintf("panel-access-%d-%d", nowMillis, sequence),
		Source:      "api",
		RequestID:   fmt.Sprintf("panel-access-request-%d-%d", nowMillis, sequence),
		Actor:       identity.Name,
		Role:        roleLabel(identity),
		Scope:       "panel-access",
		Action:      "panel.access",
		Command:     "panel",
		Target:      target,
		StartedAtMS: nowMillis,
		EndedAtMS:   nowMillis,
		Status:      accessAuditStatus(statusCode),
		Output: []string{
			"method=" + r.Method,
			"http_status=" + strconv.Itoa(statusCode),
		},
	}
	if r.Header != nil {
		if requestID := sanitizeDetail(r.Header.Get("X-Request-Id"), 128); requestID != "" {
			record.RequestID = s.redact(requestID)
		}
	}
	_ = operations.Append(s.accessAuditLogPath, record, operations.DefaultMaxLogBytes, s.token)
}
