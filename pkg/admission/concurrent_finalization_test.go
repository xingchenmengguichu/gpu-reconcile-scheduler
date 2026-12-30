package admission

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

type terminalActionRequest struct {
	kind      string
	requestID string
	evidence  lease.TerminalEvidence
}

type terminalActionResult struct {
	kind          string
	requestID     string
	status        int
	leaseResponse LeaseResponse
	errorResponse ErrorResponse
}

func newConcurrentFinalizationHandler(t *testing.T, auditPath string) (*Handler, *lease.Store, *AuditLog) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{conformanceAdmissionCard()}}
	audit, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewActiveHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 128, MaxAgeMillis: 1000},
		Cards:                source,
		Callers:              activeOwnerObserverCallers(),
		EvidenceMaxAgeMillis: 1000,
		Audit:                audit,
		Now:                  func() int64 { return conformanceAdmissionNow },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	t.Cleanup(func() { _ = audit.Close() })
	return handler, store, audit
}

func runTerminalActionMatrix(t *testing.T, handler *Handler, leaseID string, requests []terminalActionRequest) []terminalActionResult {
	t.Helper()
	barrierRequests := make([]barrierRequest, len(requests))
	for index := range requests {
		evidence := requests[index].evidence
		barrierRequests[index] = barrierRequest{
			method: http.MethodPost,
			path:   "/" + requests[index].kind,
			body: LeaseIDRequest{
				LeaseID:          leaseID,
				RequestID:        requests[index].requestID,
				TerminalEvidence: &evidence,
			},
			token: "observer-token",
		}
	}
	results := runBarrierRequests(t, handler.Mux(), barrierRequests)
	decoded := make([]terminalActionResult, len(results))
	for index, result := range results {
		if result.err != nil {
			t.Fatalf("terminal request %d failed: %v", index, result.err)
		}
		decoded[index] = terminalActionResult{
			kind:      requests[index].kind,
			requestID: requests[index].requestID,
			status:    result.status,
		}
		if result.status == http.StatusOK {
			if err := json.Unmarshal(result.body, &decoded[index].leaseResponse); err != nil {
				t.Fatalf("decode terminal response %d: %v body=%s", index, err, result.body)
			}
		} else if err := json.Unmarshal(result.body, &decoded[index].errorResponse); err != nil {
			t.Fatalf("decode terminal error %d: %v body=%s", index, err, result.body)
		}
	}
	return decoded
}

func assertTerminalCapacityReturnedOnce(t *testing.T, store *lease.Store, leaseID, podUID string, wantState model.LeaseState) {
	t.Helper()
	leases := store.Manager().List()
	if len(leases) != 1 {
		t.Fatalf("leases after terminal finalization = %+v, want one terminal lease", leases)
	}
	current := leases[0]
	if current.ID != leaseID || current.State != wantState || current.EndMillis != conformanceAdmissionNow ||
		current.PodUID != podUID {
		t.Fatalf("terminal lease = %+v, want %s lease %q bound to %q ending at %d", current, wantState, leaseID, podUID, conformanceAdmissionNow)
	}
	live, terminal := 0, 0
	for _, record := range leases {
		switch record.State {
		case model.LeasePending, model.LeaseActive:
			live++
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			terminal++
		}
	}
	if live != 0 || terminal != 1 {
		t.Fatalf("terminal lease counts live=%d terminal=%d, want 0/1", live, terminal)
	}
	effective := lease.EffectiveCard(conformanceAdmissionCard(), leases)
	if effective.UsedSlices != 0 || effective.DeclaredFreeMiB != 2048 || effective.MeasuredFreeMiB != 1664 {
		t.Fatalf("effective card = %+v, want full capacity returned once", effective)
	}
	expectedEvidence := conformanceAdmissionEvidence(leaseID, podUID, conformanceAdmissionNow)
	expectedEvidence.ObservedBy = "observer"
	stored, ok := store.TerminalEvidenceFor(leaseID)
	if !ok || stored != expectedEvidence {
		t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, expectedEvidence)
	}
}

func terminalAuditCounts(t *testing.T, audit *AuditLog, auditPath string) (okCount, replayCount, errorCount int) {
	t.Helper()
	if err := audit.Close(); err != nil {
		t.Fatalf("close audit log: %v", err)
	}
	events, err := ReadAuditLog(auditPath)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	for _, event := range events {
		if event.Kind != "complete" && event.Kind != "abort" {
			continue
		}
		switch event.Outcome {
		case "ok":
			okCount++
		case "replay":
			replayCount++
		case "error":
			errorCount++
		}
	}
	return okCount, replayCount, errorCount
}

func TestConcurrentTerminalFinalizationReturnsCapacityOnce(t *testing.T) {
	const workers = 8
	cases := []struct {
		name           string
		buildRequests  func(leaseID, podUID string) []terminalActionRequest
		wantOK         int
		wantReplayed   int
		wantConflict   int
		wantBadRequest int
	}{
		{
			name: "duplicate complete request",
			buildRequests: func(leaseID, podUID string) []terminalActionRequest {
				evidence := conformanceAdmissionEvidence(leaseID, podUID, conformanceAdmissionNow)
				requests := make([]terminalActionRequest, workers)
				for index := range requests {
					requests[index] = terminalActionRequest{kind: "complete", requestID: "finalize-shared", evidence: evidence}
				}
				return requests
			},
			wantOK:       workers,
			wantReplayed: workers - 1,
		},
		{
			name: "distinct complete requests",
			buildRequests: func(leaseID, podUID string) []terminalActionRequest {
				evidence := conformanceAdmissionEvidence(leaseID, podUID, conformanceAdmissionNow)
				requests := make([]terminalActionRequest, workers)
				for index := range requests {
					requests[index] = terminalActionRequest{
						kind: "complete", requestID: fmt.Sprintf("finalize-distinct-%d", index), evidence: evidence,
					}
				}
				return requests
			},
			wantOK:       1,
			wantConflict: workers - 1,
		},
		{
			name: "duplicate abort request",
			buildRequests: func(leaseID, podUID string) []terminalActionRequest {
				evidence := conformanceAdmissionEvidence(leaseID, podUID, conformanceAdmissionNow)
				requests := make([]terminalActionRequest, workers)
				for index := range requests {
					requests[index] = terminalActionRequest{kind: "abort", requestID: "finalize-abort-shared", evidence: evidence}
				}
				return requests
			},
			wantOK:       workers,
			wantReplayed: workers - 1,
		},
		{
			name: "mixed kinds with shared request id",
			buildRequests: func(leaseID, podUID string) []terminalActionRequest {
				evidence := conformanceAdmissionEvidence(leaseID, podUID, conformanceAdmissionNow)
				requests := make([]terminalActionRequest, 0, workers)
				for index := 0; index < workers; index++ {
					kind := "complete"
					if index%2 == 1 {
						kind = "abort"
					}
					requests = append(requests, terminalActionRequest{
						kind: kind, requestID: "finalize-mixed-shared", evidence: evidence,
					})
				}
				return requests
			},
			wantOK:       workers / 2,
			wantReplayed: workers/2 - 1,
			wantConflict: workers / 2,
		},
		{
			name: "mixed kinds with distinct request ids",
			buildRequests: func(leaseID, podUID string) []terminalActionRequest {
				evidence := conformanceAdmissionEvidence(leaseID, podUID, conformanceAdmissionNow)
				requests := make([]terminalActionRequest, 0, workers)
				for index := 0; index < workers; index++ {
					kind := "complete"
					if index%2 == 1 {
						kind = "abort"
					}
					requests = append(requests, terminalActionRequest{
						kind: kind, requestID: fmt.Sprintf("finalize-mixed-distinct-%d", index), evidence: evidence,
					})
				}
				return requests
			},
			wantOK:       1,
			wantConflict: workers - 1,
		},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			auditPath := filepath.Join(t.TempDir(), "events.jsonl")
			handler, store, audit := newConcurrentFinalizationHandler(t, auditPath)
			podID := "pod-finalize-" + strings.ReplaceAll(testCase.name, " ", "-")
			active := reserveConformanceAdmissionLease(t, handler, podID)
			podUID := conformanceAdmissionPod(podID).PodUID
			requests := testCase.buildRequests(active.Lease.ID, podUID)
			revisionBefore := store.Revision()

			results := runTerminalActionMatrix(t, handler, active.Lease.ID, requests)
			winnerKind := ""
			nonReplayed := 0
			for index, result := range results {
				if result.status != http.StatusOK || result.leaseResponse.Replayed {
					continue
				}
				nonReplayed++
				winnerKind = result.kind
				if winnerKind != "complete" && winnerKind != "abort" {
					t.Fatalf("result %d non-replayed kind = %q, want complete or abort", index, winnerKind)
				}
			}
			if nonReplayed != 1 {
				t.Fatalf("non-replayed finalization responses = %d, want 1", nonReplayed)
			}
			winnerState := model.LeaseReleased
			if winnerKind == "abort" {
				winnerState = model.LeaseFailed
			}
			okCount, replayedCount, conflictCount, badRequestCount := 0, 0, 0, 0
			for index, result := range results {
				switch result.status {
				case http.StatusOK:
					okCount++
					response := result.leaseResponse
					if response.Lease.ID != active.Lease.ID || response.Lease.EndMillis != conformanceAdmissionNow {
						t.Fatalf("result %d release response = %+v, want lease %q ending at %d", index, response, active.Lease.ID, conformanceAdmissionNow)
					}
					if model.LeaseState(response.Lease.State) != winnerState {
						t.Fatalf("result %d response state = %q, want %q", index, response.Lease.State, winnerState)
					}
					if result.kind != winnerKind {
						t.Fatalf("result %d accepted kind %q, want winner kind %q", index, result.kind, winnerKind)
					}
					if response.Replayed {
						replayedCount++
					}
				case http.StatusConflict:
					conflictCount++
					if result.errorResponse.Error == "" {
						t.Fatalf("result %d conflict response missing error message: %+v", index, result.errorResponse)
					}
				case http.StatusBadRequest:
					badRequestCount++
					if result.errorResponse.Code != ErrorCodeInvalidTerminalEvidence {
						t.Fatalf("result %d bad request code = %q, want %q", index, result.errorResponse.Code, ErrorCodeInvalidTerminalEvidence)
					}
				default:
					t.Fatalf("result %d status = %d body = %+v", index, result.status, result.errorResponse)
				}
			}
			if okCount != testCase.wantOK || replayedCount != testCase.wantReplayed ||
				conflictCount != testCase.wantConflict || badRequestCount != testCase.wantBadRequest {
				t.Fatalf("terminal outcomes ok=%d replayed=%d conflict=%d bad_request=%d, want %d/%d/%d/%d",
					okCount, replayedCount, conflictCount, badRequestCount,
					testCase.wantOK, testCase.wantReplayed, testCase.wantConflict, testCase.wantBadRequest)
			}
			if store.Revision() != revisionBefore+1 {
				t.Fatalf("revision after concurrent finalization = %d, want %d", store.Revision(), revisionBefore+1)
			}
			assertTerminalCapacityReturnedOnce(t, store, active.Lease.ID, podUID, winnerState)
			okAudit, replayAudit, errorAudit := terminalAuditCounts(t, audit, auditPath)
			if okAudit != 1 || replayAudit != replayedCount || errorAudit != conflictCount+badRequestCount {
				t.Fatalf("terminal audit ok=%d replay=%d error=%d, want 1/%d/%d",
					okAudit, replayAudit, errorAudit, replayedCount, conflictCount+badRequestCount)
			}
			if current, ok := store.Manager().Get(active.Lease.ID); !ok || current.EndMillis != conformanceAdmissionNow {
				t.Fatalf("lease after audit = %+v ok=%v, want terminal at %d", current, ok, conformanceAdmissionNow)
			}
		})
	}
}

func TestConcurrentTerminalEvidenceReplayIsDeterministic(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "events.jsonl")
	handler, store, audit := newConcurrentFinalizationHandler(t, auditPath)
	podID := "pod-concurrent-evidence-replay"
	active := reserveConformanceAdmissionLease(t, handler, podID)
	podUID := conformanceAdmissionPod(podID).PodUID
	evidence := conformanceAdmissionEvidence(active.Lease.ID, podUID, conformanceAdmissionNow)
	initial := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "finalize-replay", TerminalEvidence: &evidence,
	}, "observer-token")
	if initial.Code != http.StatusOK {
		t.Fatalf("initial complete = %d %s", initial.Code, initial.Body.String())
	}
	var initialResponse LeaseResponse
	if err := json.Unmarshal(initial.Body.Bytes(), &initialResponse); err != nil {
		t.Fatal(err)
	}
	if initialResponse.Replayed || initialResponse.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("initial complete response = %+v, want non-replayed released lease", initialResponse)
	}
	revisionAfterCommit := store.Revision()
	stored, ok := store.TerminalEvidenceFor(active.Lease.ID)
	if !ok {
		t.Fatal("initial complete did not store evidence")
	}

	requests := make([]terminalActionRequest, 0, 10)
	for index := 0; index < 2; index++ {
		requests = append(requests, terminalActionRequest{kind: "complete", requestID: "finalize-replay", evidence: evidence})
	}
	observedEarlier := evidence
	observedEarlier.ObservedAtMillis = conformanceAdmissionNow - 100
	for index := 0; index < 2; index++ {
		requests = append(requests, terminalActionRequest{kind: "complete", requestID: "finalize-replay", evidence: observedEarlier})
	}
	tampered := evidence
	tampered.PodUID = "pod-uid-other"
	for index := 0; index < 2; index++ {
		requests = append(requests, terminalActionRequest{kind: "complete", requestID: "finalize-replay", evidence: tampered})
	}
	for index := 0; index < 2; index++ {
		requests = append(requests, terminalActionRequest{kind: "abort", requestID: "finalize-replay", evidence: evidence})
	}
	for index := 0; index < 2; index++ {
		requests = append(requests, terminalActionRequest{
			kind: "complete", requestID: fmt.Sprintf("finalize-replay-new-%d", index), evidence: evidence,
		})
	}

	results := runTerminalActionMatrix(t, handler, active.Lease.ID, requests)
	okCount, replayedCount, invalidCount, conflictCount := 0, 0, 0, 0
	for index, result := range results {
		switch result.status {
		case http.StatusOK:
			okCount++
			if !result.leaseResponse.Replayed || result.leaseResponse.Lease.ID != active.Lease.ID ||
				result.leaseResponse.Lease.State != string(model.LeaseReleased) ||
				result.leaseResponse.Lease.EndMillis != initialResponse.Lease.EndMillis {
				t.Fatalf("replay result %d = %+v, want replayed released lease", index, result.leaseResponse)
			}
			replayedCount++
		case http.StatusBadRequest:
			invalidCount++
			if result.errorResponse.Code != ErrorCodeInvalidTerminalEvidence {
				t.Fatalf("invalid replay result %d code = %q, want %q", index, result.errorResponse.Code, ErrorCodeInvalidTerminalEvidence)
			}
		case http.StatusConflict:
			conflictCount++
			if result.errorResponse.Error == "" {
				t.Fatalf("conflict replay result %d missing error message", index)
			}
		default:
			t.Fatalf("replay result %d status = %d body = %+v", index, result.status, result.errorResponse)
		}
	}
	if okCount != 4 || replayedCount != 4 || invalidCount != 2 || conflictCount != 4 {
		t.Fatalf("concurrent replay outcomes ok=%d replayed=%d invalid=%d conflict=%d, want 4/4/2/4",
			okCount, replayedCount, invalidCount, conflictCount)
	}
	if store.Revision() != revisionAfterCommit {
		t.Fatalf("concurrent replay changed revision to %d, want %d", store.Revision(), revisionAfterCommit)
	}
	assertTerminalCapacityReturnedOnce(t, store, active.Lease.ID, podUID, model.LeaseReleased)
	if current, ok := store.TerminalEvidenceFor(active.Lease.ID); !ok || current != stored {
		t.Fatalf("stored evidence after concurrent replay = %+v ok=%v, want unchanged %+v", current, ok, stored)
	}
	okAudit, replayAudit, errorAudit := terminalAuditCounts(t, audit, auditPath)
	if okAudit != 1 || replayAudit != replayedCount || errorAudit != invalidCount+conflictCount {
		t.Fatalf("terminal audit ok=%d replay=%d error=%d, want 1/%d/%d",
			okAudit, replayAudit, errorAudit, replayedCount, invalidCount+conflictCount)
	}
}
