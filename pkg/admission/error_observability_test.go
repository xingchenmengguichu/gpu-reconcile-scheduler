package admission

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
)

func TestCommitUncertainErrorCodeAndMetric(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	rec := httptest.NewRecorder()
	err := fmt.Errorf("lease: persist admission: %w: injected directory sync failure", lease.ErrCommitUncertain)
	handler.writeLeaseError(rec, "admit", err)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("commit uncertain status = %d, want 500", rec.Code)
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != ErrorCodeCommitUncertain {
		t.Fatalf("commit uncertain code = %q, want %q", body.Code, ErrorCodeCommitUncertain)
	}
	if !strings.Contains(body.Error, "journal committed") {
		t.Fatalf("commit uncertain message = %q", body.Error)
	}
	var metricsBody bytes.Buffer
	if err := handler.registry.WritePrometheus(&metricsBody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(metricsBody.String(), `admission_commit_uncertain_total{method="admit"} 1`) {
		t.Fatalf("commit uncertain metric missing:\n%s", metricsBody.String())
	}
}

func TestGenericErrorOmitsCode(t *testing.T) {
	rec := httptest.NewRecorder()
	writeLeaseError(rec, errors.New("boom"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("generic status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"code"`) {
		t.Fatalf("generic error body includes a code: %s", rec.Body.String())
	}
}

func TestFencedAndStaleWriterCounters(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	rec := httptest.NewRecorder()
	handler.writeLeaseError(rec, "status", fmt.Errorf("%w: journal epoch is newer", lease.ErrFenced))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("fenced status = %d, want 503", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.writeLeaseError(rec, "admit", fmt.Errorf("%w: journal revision changed", lease.ErrStaleRevision))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("stale revision status = %d, want 503", rec.Code)
	}
	var metricsBody bytes.Buffer
	if err := handler.registry.WritePrometheus(&metricsBody); err != nil {
		t.Fatal(err)
	}
	body := metricsBody.String()
	for _, want := range []string{
		`admission_fenced_total{method="status"} 1`,
		`admission_stale_writer_total{method="admit"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
}

func TestStatusAndMetricsExposeHolderEpochRevision(t *testing.T) {
	handler, _ := newTestHandler(t, "")
	handler.holder = "writer-a"
	rec := doJSON(t, handler.Mux(), http.MethodGet, "/status", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var status StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Holder != "writer-a" {
		t.Fatalf("status holder = %q, want writer-a", status.Holder)
	}
	if rec = doJSON(t, handler.Mux(), http.MethodGet, "/metrics", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("metrics code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`admission_journal_holder_info{holder="writer-a"} 1`,
		`admission_journal_epoch 0`,
		`admission_journal_revision 0`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
}
