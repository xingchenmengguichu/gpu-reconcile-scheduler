package admission

import (
	"net/http"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
)

func TestAdmissionMetrics(t *testing.T) {
	handler, _ := newTestHandler(t, "secret")
	mux := handler.Mux()
	card := testCard()
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024}, Card: card,
	}, "secret"); rec.Code != http.StatusOK {
		t.Fatalf("admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, mux, http.MethodPost, "/admit", AdmitRequest{
		Pod: protocol.Pod{ID: "pod-2", Slices: 3, MemoryMiB: 1024}, Card: card,
	}, "secret"); rec.Code != http.StatusConflict {
		t.Fatalf("rejected admit code = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec := doJSON(t, mux, http.MethodGet, "/metrics", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics code = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`admission_requests_total{method="admit"} 2`,
		`admission_errors_total{code="conflict",method="admit"} 1`,
		`admission_leases{state="active"} 1`,
		`admission_leases{state="released"} 0`,
		`admission_journal_epoch 0`,
		`admission_journal_revision 1`,
		`admission_ready 1`,
		`admission_request_duration_seconds_count`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}
