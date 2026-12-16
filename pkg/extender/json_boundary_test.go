package extender

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func TestExtenderRejectsTrailingJSON(t *testing.T) {
	h := NewHandler(reconcile.Gate{MarginMiB: 512}, metrics.New())
	bodies := map[string]string{
		"second object":  `{}{}`,
		"trailing bytes": `{} garbage`,
		"trailing array": `{} []`,
	}
	handlers := map[string]http.HandlerFunc{
		"filter":           h.filter,
		"prioritize":       h.prioritize,
		"preempt":          h.preempt,
		"standard_filter":  h.standardFilter,
		"standard_prior":   h.standardPrioritize,
		"standard_preempt": h.standardPreempt,
	}
	for handlerName, handler := range handlers {
		for bodyName, body := range bodies {
			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
			rec := httptest.NewRecorder()
			handler(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s with %s: status = %d, want 400, body=%s", handlerName, bodyName, rec.Code, rec.Body.String())
			}
			if rec.Body.Len() == 0 {
				t.Fatalf("%s with %s: empty error body", handlerName, bodyName)
			}
		}
	}
}
