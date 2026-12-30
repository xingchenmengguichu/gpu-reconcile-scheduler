package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func testGate() reconcile.Gate {
	return reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}
}

func admitActiveForEvidence(t *testing.T, handler *Handler, podID, requestID string) LeaseResponse {
	t.Helper()
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/admit", AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: 1, MemoryMiB: 1024},
		Card:      testCard(),
		RequestID: requestID,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admit code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Lease.State != string(model.LeaseActive) {
		t.Fatalf("admitted lease state = %q, want active", resp.Lease.State)
	}
	return resp
}

func TestTerminalEvidenceRequiredRejectsActiveCompletionWithoutEvidence(t *testing.T) {
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:                   store,
		Gate:                    testGate(),
		AllowRequestCards:       true,
		RequireTerminalEvidence: true,
		Now:                     func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	admitted := admitActiveForEvidence(t, handler, "pod-evidence", "create-evidence")
	revision := store.Revision()

	assertRejected := func(path, requestID string, evidence *lease.TerminalEvidence, wantCode int, wantErrCode string) {
		t.Helper()
		rec := doJSON(t, handler.Mux(), http.MethodPost, path, LeaseIDRequest{
			LeaseID: admitted.Lease.ID, RequestID: requestID, TerminalEvidence: evidence,
		}, "")
		if rec.Code != wantCode {
			t.Fatalf("%s code = %d, want %d, body = %s", path, rec.Code, wantCode, rec.Body.String())
		}
		if rec.Code >= 400 {
			var body ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != wantErrCode {
				t.Fatalf("%s code = %q, want %q", path, body.Code, wantErrCode)
			}
		}
	}
	assertRejected("/complete", "complete-missing", nil, http.StatusConflict, ErrorCodeTerminalEvidenceRequired)
	assertRejected("/complete", "complete-partial", &lease.TerminalEvidence{PodGone: true, ObservedAtMillis: now}, http.StatusConflict, ErrorCodeTerminalEvidenceRequired)
	assertRejected("/complete", "complete-v1", &lease.TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: now}, http.StatusConflict, ErrorCodeTerminalEvidenceRequired)
	assertRejected("/complete", "complete-partial-v2", &lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: now, PodGoneAtMillis: now - 100,
	}, http.StatusConflict, ErrorCodeTerminalEvidenceRequired)
	assertRejected("/complete", "complete-future", &lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true, ObservedAtMillis: now + 1,
		PodGoneAtMillis: now + 1, DeviceReleasedAtMillis: now + 1,
	}, http.StatusBadRequest, ErrorCodeInvalidTerminalEvidence)

	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if store.Revision() != revision || snap.Leases[0].State != model.LeaseActive {
		t.Fatalf("rejected completion changed lease/revision: revision=%d lease=%+v", store.Revision(), snap.Leases[0])
	}

	// Evidence supplied on a non-terminal endpoint is rejected.
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/heartbeat", LeaseIDRequest{
		LeaseID: admitted.Lease.ID, TerminalEvidence: &lease.TerminalEvidence{PodGone: true, DeviceReleased: true, ObservedAtMillis: now},
	}, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("heartbeat with evidence code = %d, body = %s", rec.Code, rec.Body.String())
	}

	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: now, PodGoneAtMillis: now, DeviceReleasedAtMillis: now,
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: admitted.Lease.ID, RequestID: "complete-ok", TerminalEvidence: &evidence,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete with evidence code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var completed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("completed lease state = %q, want released", completed.Lease.State)
	}
}

func TestTerminalEvidenceRequiredAbortRejectsWithoutEvidence(t *testing.T) {
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:                   store,
		Gate:                    testGate(),
		AllowRequestCards:       true,
		RequireTerminalEvidence: true,
		Now:                     func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	admitted := admitActiveForEvidence(t, handler, "pod-abort", "create-abort")
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/abort", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("abort without evidence code = %d, body = %s", rec.Code, rec.Body.String())
	}
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: now, PodGoneAtMillis: now, DeviceReleasedAtMillis: now,
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/abort", LeaseIDRequest{
		LeaseID: admitted.Lease.ID, RequestID: "abort-ok", TerminalEvidence: &evidence,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("abort with evidence code = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestTerminalEvidenceDefaultOffPreservesLegacyCompletion(t *testing.T) {
	now := int64(1500)
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		Store:             store,
		Gate:              testGate(),
		AllowRequestCards: true,
		Now:               func() int64 { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	admitted := admitActiveForEvidence(t, handler, "pod-legacy-complete", "create-legacy-complete")
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{LeaseID: admitted.Lease.ID}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy complete code = %d, body = %s", rec.Code, rec.Body.String())
	}
}
