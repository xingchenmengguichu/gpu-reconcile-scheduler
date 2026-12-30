package admission

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newTerminalEvidenceReplayHandler(t *testing.T, journalPath string, now *int64) (*Handler, *lease.Store) {
	t.Helper()
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{conformanceAdmissionCard()}}
	handler, err := NewActiveHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 128, MaxAgeMillis: 1000},
		Cards:                source,
		Callers:              activeOwnerObserverCallers(),
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return *now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	return handler, store
}

func TestActiveAdmissionTerminalEvidenceReplayNormalizesObservedTimestamp(t *testing.T) {
	now := conformanceAdmissionNow
	journalPath := filepath.Join(t.TempDir(), "leases.json")
	handler, store := newTerminalEvidenceReplayHandler(t, journalPath, &now)
	podID := "pod-replay-normalized"
	active := reserveConformanceAdmissionLease(t, handler, podID)
	podIdentity := conformanceAdmissionPod(podID).PodUID
	completionNow := conformanceAdmissionNow + 200
	evidence := func() lease.TerminalEvidence {
		return lease.TerminalEvidence{
			PodGone: true, DeviceReleased: true,
			ObservedAtMillis:       conformanceAdmissionNow - 200,
			PodGoneAtMillis:        conformanceAdmissionNow + 100,
			DeviceReleasedAtMillis: completionNow,
			LeaseID:                active.Lease.ID,
			PodUID:                 podIdentity,
			CardID:                 "card-a",
			Node:                   "node-a",
		}
	}
	request := func() LeaseIDRequest {
		payload := evidence()
		return LeaseIDRequest{
			LeaseID: active.Lease.ID, RequestID: "complete-replay-normalized", TerminalEvidence: &payload,
		}
	}
	now = completionNow

	recorder := doJSON(t, handler.Mux(), http.MethodPost, "/complete", request(), "observer-token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("initial complete = %d %s", recorder.Code, recorder.Body.String())
	}
	var completed LeaseResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Replayed || completed.Lease.State != string(model.LeaseReleased) || completed.Lease.EndMillis != completionNow {
		t.Fatalf("completed lease = %+v, want newly released at %d", completed, completionNow)
	}
	want := evidence()
	want.ObservedAtMillis = want.DeviceReleasedAtMillis
	want.ObservedBy = "observer"
	stored, ok := store.TerminalEvidenceFor(active.Lease.ID)
	if !ok || stored != want {
		t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, want)
	}
	revision := store.Revision()

	recorder = doJSON(t, handler.Mux(), http.MethodPost, "/complete", request(), "observer-token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("same-payload replay = %d %s", recorder.Code, recorder.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.ID != active.Lease.ID ||
		replayed.Lease.State != string(model.LeaseReleased) || replayed.Lease.EndMillis != completionNow {
		t.Fatalf("replayed completion = %+v, want same terminal lease", replayed)
	}
	if store.Revision() != revision {
		t.Fatalf("same-payload replay changed revision to %d, want %d", store.Revision(), revision)
	}
	if current, ok := store.TerminalEvidenceFor(active.Lease.ID); !ok || current != want {
		t.Fatalf("same-payload replay changed stored evidence: %+v ok=%v", current, ok)
	}

	tampered := []struct {
		name       string
		mutate     func(*lease.TerminalEvidence)
		wantStatus int
		wantCode   string
	}{
		{
			name:       "different pod gone timestamp",
			mutate:     func(evidence *lease.TerminalEvidence) { evidence.PodGoneAtMillis = conformanceAdmissionNow + 50 },
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidTerminalEvidence,
		},
		{
			name:       "different device release timestamp",
			mutate:     func(evidence *lease.TerminalEvidence) { evidence.DeviceReleasedAtMillis = completionNow - 100 },
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidTerminalEvidence,
		},
		{
			name:       "missing pod gone",
			mutate:     func(evidence *lease.TerminalEvidence) { evidence.PodGone = false },
			wantStatus: http.StatusConflict,
			wantCode:   ErrorCodeTerminalEvidenceRequired,
		},
		{
			name:       "missing device released",
			mutate:     func(evidence *lease.TerminalEvidence) { evidence.DeviceReleased = false },
			wantStatus: http.StatusConflict,
			wantCode:   ErrorCodeTerminalEvidenceRequired,
		},
		{
			name:       "wrong pod identity",
			mutate:     func(evidence *lease.TerminalEvidence) { evidence.PodUID = "pod-uid-other" },
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidTerminalEvidence,
		},
	}
	for _, testCase := range tampered {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			altered := request()
			testCase.mutate(altered.TerminalEvidence)
			recorder := doJSON(t, handler.Mux(), http.MethodPost, "/complete", altered, "observer-token")
			if recorder.Code != testCase.wantStatus {
				t.Fatalf("altered replay = %d %s, want %d", recorder.Code, recorder.Body.String(), testCase.wantStatus)
			}
			if body := decodeErrorResponse(t, recorder.Body.Bytes()); body.Code != testCase.wantCode {
				t.Fatalf("altered replay code = %q, want %q", body.Code, testCase.wantCode)
			}
			if store.Revision() != revision {
				t.Fatalf("altered replay changed revision to %d, want %d", store.Revision(), revision)
			}
			if current, ok := store.TerminalEvidenceFor(active.Lease.ID); !ok || current != want {
				t.Fatalf("altered replay changed stored evidence: %+v ok=%v", current, ok)
			}
		})
	}

	reopenedHandler, reopenedStore := newTerminalEvidenceReplayHandler(t, journalPath, &now)
	if reopenedStore.Revision() != revision {
		t.Fatalf("reopened revision = %d, want %d", reopenedStore.Revision(), revision)
	}
	restored, ok := reopenedStore.TerminalEvidenceFor(active.Lease.ID)
	if !ok || restored != want {
		t.Fatalf("reopened evidence = %+v ok=%v, want %+v", restored, ok, want)
	}
	recorder = doJSON(t, reopenedHandler.Mux(), http.MethodPost, "/complete", request(), "observer-token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("reopened replay = %d %s", recorder.Code, recorder.Body.String())
	}
	var reopenedReplay LeaseResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &reopenedReplay); err != nil {
		t.Fatal(err)
	}
	if !reopenedReplay.Replayed || reopenedReplay.Lease.EndMillis != completionNow {
		t.Fatalf("reopened replay = %+v, want same terminal lease", reopenedReplay)
	}
	if reopenedStore.Revision() != revision {
		t.Fatalf("reopened replay changed revision to %d, want %d", reopenedStore.Revision(), revision)
	}

	altered := request()
	altered.TerminalEvidence.DeviceReleasedAtMillis = completionNow - 100
	recorder = doJSON(t, reopenedHandler.Mux(), http.MethodPost, "/complete", altered, "observer-token")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("reopened altered replay = %d %s, want 400", recorder.Code, recorder.Body.String())
	}
	if body := decodeErrorResponse(t, recorder.Body.Bytes()); body.Code != ErrorCodeInvalidTerminalEvidence {
		t.Fatalf("reopened altered replay code = %q, want %q", body.Code, ErrorCodeInvalidTerminalEvidence)
	}
	if reopenedStore.Revision() != revision {
		t.Fatalf("reopened altered replay changed revision to %d, want %d", reopenedStore.Revision(), revision)
	}
}
