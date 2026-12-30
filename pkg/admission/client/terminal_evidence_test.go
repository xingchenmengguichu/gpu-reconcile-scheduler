package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
)

func TestClientTerminalEvidenceMethodsSendEvidence(t *testing.T) {
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:                   store,
		AllowRequestCards:       true,
		RequireTerminalEvidence: true,
		Now:                     func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler.Mux())
	t.Cleanup(server.Close)
	c, err := New(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}

	admitted, err := c.Admit(context.Background(), admission.AdmitRequest{
		Pod:  protocol.Pod{ID: "pod-evidence-client", Slices: 1, MemoryMiB: 1024},
		Card: protocol.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredAtMillis: 1000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CompleteWithRequestID(context.Background(), admitted.Lease.ID, "complete-no-evidence"); err == nil {
		t.Fatal("CompleteWithRequestID succeeded without evidence under strict admission")
	}
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: now, PodGoneAtMillis: now, DeviceReleasedAtMillis: now,
	}
	completed, err := c.CompleteLeaseWithEvidence(context.Background(), admitted.Lease.ID, "complete-with-evidence", evidence)
	if err != nil {
		t.Fatal(err)
	}
	if string(completed.State) != "released" {
		t.Fatalf("completed state = %q, want released", completed.State)
	}
}

func TestClientTerminalEvidenceErrorHelpers(t *testing.T) {
	c := responseServer(t, http.StatusConflict, `{"error":"terminal evidence required","code":"terminal_evidence_required"}`)
	_, err := c.CompleteWithEvidence(context.Background(), "lease-1", "req-1", lease.TerminalEvidence{})
	if err == nil {
		t.Fatal("CompleteWithEvidence succeeded on 409")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != admission.ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("err = %v, want terminal_evidence_required APIError", err)
	}
	bad := responseServer(t, http.StatusBadRequest, `{"error":"bad evidence","code":"invalid_terminal_evidence"}`)
	_, err = bad.AbortWithEvidence(context.Background(), "lease-1", "req-1", lease.TerminalEvidence{})
	if err == nil {
		t.Fatal("AbortWithEvidence succeeded on 400")
	}
	if !errors.As(err, &apiErr) || apiErr.Code != admission.ErrorCodeInvalidTerminalEvidence {
		t.Fatalf("err = %v, want invalid_terminal_evidence APIError", err)
	}
}
