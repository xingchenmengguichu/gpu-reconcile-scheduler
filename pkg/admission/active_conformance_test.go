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

const conformanceAdmissionNow int64 = 1500

func conformanceAdmissionCard() model.Card {
	return model.Card{
		ID:                 "card-a",
		Node:               "node-a",
		Form:               model.FormTimeSlice,
		SliceCount:         2,
		UsedSlices:         0,
		MemoryMiB:          2048,
		DeclaredFreeMiB:    2048,
		MeasuredFreeMiB:    1664,
		MeasuredUsedMiB:    384,
		MeasuredSliceKnown: true,
		MeasuredUsedSlices: 0,
		MeasuredAtMillis:   1000,
	}
}

func conformanceAdmissionPod(id string) protocol.Pod {
	return protocol.Pod{
		ID:        id,
		PodUID:    "pod-uid-" + id,
		Slices:    1,
		MemoryMiB: 1536,
	}
}

func conformanceAdmissionEvidence(leaseID, podUID string, observedAtMillis int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       observedAtMillis,
		PodGoneAtMillis:        observedAtMillis,
		DeviceReleasedAtMillis: observedAtMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 "card-a",
		Node:                   "node-a",
	}
}

func newConformanceAdmissionHandler(t *testing.T) (*Handler, *lease.Store, *mutableCardSource) {
	t.Helper()
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{conformanceAdmissionCard()}}
	handler, err := NewActiveHandler(Config{
		Store: store,
		Gate:  reconcile.Gate{MarginMiB: 128, MaxAgeMillis: 1000},
		Cards: source,
		Callers: []Caller{
			{Name: "owner", Token: "owner-token"},
			{Name: "observer", Token: "observer-token", EvidenceObserver: true},
		},
		EvidenceMaxAgeMillis: 1000,
		Now:                  func() int64 { return conformanceAdmissionNow },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	return handler, store, source
}

func reserveConformanceAdmissionLease(t *testing.T, handler *Handler, podID string) LeaseResponse {
	t.Helper()
	pod := conformanceAdmissionPod(podID)
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod:       pod,
		CardID:    "card-a",
		Node:      "node-a",
		RequestID: "reserve-" + podID,
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve %s = %d %s", podID, rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	if reserved.Lease.State != string(model.LeasePending) || reserved.Lease.PodUID != pod.PodUID {
		t.Fatalf("reserved lease = %+v, want pending with pod UID %q", reserved.Lease, pod.PodUID)
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-" + podID,
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("activate %s = %d %s", podID, rec.Code, rec.Body.String())
	}
	var activated LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &activated); err != nil {
		t.Fatal(err)
	}
	if activated.Lease.State != string(model.LeaseActive) || activated.Lease.PodUID != pod.PodUID {
		t.Fatalf("activated lease = %+v, want active with pod UID %q", activated.Lease, pod.PodUID)
	}
	return activated
}

func assertConformanceLeaseActive(t *testing.T, store *lease.Store, leaseID string) {
	t.Helper()
	current, ok := store.Manager().Get(leaseID)
	if !ok || current.State != model.LeaseActive || current.EndMillis != 0 {
		t.Fatalf("lease %s = %+v ok=%v, want unchanged active", leaseID, current, ok)
	}
	if _, ok := store.TerminalEvidenceFor(leaseID); ok {
		t.Fatalf("lease %s unexpectedly has terminal evidence", leaseID)
	}
}

func TestActiveConformanceAdmissionCompletionWithoutEvidence(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	active := reserveConformanceAdmissionLease(t, handler, "pod-missing-evidence")
	revision := store.Revision()

	rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-missing",
	}, "owner-token")
	if rec.Code != http.StatusConflict {
		t.Fatalf("complete without evidence = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("complete without evidence code = %q, want %q", body.Code, ErrorCodeTerminalEvidenceRequired)
	}
	if store.Revision() != revision {
		t.Fatalf("rejected completion changed revision to %d, want %d", store.Revision(), revision)
	}
	assertConformanceLeaseActive(t, store, active.Lease.ID)
}

func TestActiveConformanceAdmissionCompletionPartialEvidence(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	active := reserveConformanceAdmissionLease(t, handler, "pod-partial-evidence")
	revision := store.Revision()

	cases := []struct {
		name      string
		requestID string
		evidence  lease.TerminalEvidence
	}{
		{
			name:      "missing device release",
			requestID: "complete-partial-pod",
			evidence:  lease.TerminalEvidence{PodGone: true, ObservedAtMillis: conformanceAdmissionNow},
		},
		{
			name:      "missing pod gone",
			requestID: "complete-partial-device",
			evidence:  lease.TerminalEvidence{DeviceReleased: true, ObservedAtMillis: conformanceAdmissionNow},
		},
		{
			name:      "missing both facts",
			requestID: "complete-partial-none",
			evidence:  lease.TerminalEvidence{ObservedAtMillis: conformanceAdmissionNow},
		},
		{
			name:      "v1 evidence without v2 timestamps",
			requestID: "complete-v1-evidence",
			evidence: lease.TerminalEvidence{
				PodGone: true, DeviceReleased: true, ObservedAtMillis: conformanceAdmissionNow,
				LeaseID: active.Lease.ID, PodUID: conformanceAdmissionPod("pod-partial-evidence").PodUID,
				CardID: "card-a", Node: "node-a",
			},
		},
		{
			name:      "partial v2 timestamps",
			requestID: "complete-partial-v2",
			evidence: lease.TerminalEvidence{
				PodGone: true, DeviceReleased: true, ObservedAtMillis: conformanceAdmissionNow,
				PodGoneAtMillis: conformanceAdmissionNow, LeaseID: active.Lease.ID,
				PodUID: conformanceAdmissionPod("pod-partial-evidence").PodUID, CardID: "card-a", Node: "node-a",
			},
		},
	}
	for _, testCase := range cases {
		evidence := testCase.evidence
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
			LeaseID: active.Lease.ID, RequestID: testCase.requestID, TerminalEvidence: &evidence,
		}, "observer-token")
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s complete = %d %s, want 409", testCase.name, rec.Code, rec.Body.String())
		}
		if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeTerminalEvidenceRequired {
			t.Fatalf("%s complete code = %q, want %q", testCase.name, body.Code, ErrorCodeTerminalEvidenceRequired)
		}
	}
	if store.Revision() != revision {
		t.Fatalf("rejected partial evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertConformanceLeaseActive(t, store, active.Lease.ID)
}

func TestActiveConformanceAdmissionCompletionWrongEvidence(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	podID := "pod-wrong-evidence"
	active := reserveConformanceAdmissionLease(t, handler, podID)
	podUID := conformanceAdmissionPod(podID).PodUID
	valid := conformanceAdmissionEvidence(active.Lease.ID, podUID, conformanceAdmissionNow)
	revision := store.Revision()

	cases := []struct {
		name      string
		requestID string
		mutate    func(*lease.TerminalEvidence)
	}{
		{
			name:      "wrong lease identity",
			requestID: "complete-wrong-lease",
			mutate:    func(evidence *lease.TerminalEvidence) { evidence.LeaseID = "lease-other" },
		},
		{
			name:      "wrong pod identity",
			requestID: "complete-wrong-pod",
			mutate:    func(evidence *lease.TerminalEvidence) { evidence.PodUID = "pod-uid-other" },
		},
		{
			name:      "wrong card identity",
			requestID: "complete-wrong-card",
			mutate:    func(evidence *lease.TerminalEvidence) { evidence.CardID = "card-other" },
		},
		{
			name:      "wrong node identity",
			requestID: "complete-wrong-node",
			mutate:    func(evidence *lease.TerminalEvidence) { evidence.Node = "node-other" },
		},
	}
	for _, testCase := range cases {
		evidence := valid
		testCase.mutate(&evidence)
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
			LeaseID: active.Lease.ID, RequestID: testCase.requestID, TerminalEvidence: &evidence,
		}, "observer-token")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s complete = %d %s, want 400", testCase.name, rec.Code, rec.Body.String())
		}
		if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeInvalidTerminalEvidence {
			t.Fatalf("%s complete code = %q, want %q", testCase.name, body.Code, ErrorCodeInvalidTerminalEvidence)
		}
	}
	if store.Revision() != revision {
		t.Fatalf("wrong evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertConformanceLeaseActive(t, store, active.Lease.ID)
}

func TestActiveConformanceAdmissionCompletionInvalidTimestamp(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	podID := "pod-invalid-timestamp"
	active := reserveConformanceAdmissionLease(t, handler, podID)
	podUID := conformanceAdmissionPod(podID).PodUID
	valid := conformanceAdmissionEvidence(active.Lease.ID, podUID, conformanceAdmissionNow)
	revision := store.Revision()

	cases := []struct {
		name           string
		requestID      string
		podGone        int64
		deviceReleased int64
	}{
		{name: "before activation", requestID: "complete-timestamp-before", podGone: conformanceAdmissionNow - 1, deviceReleased: conformanceAdmissionNow},
		{name: "negative pod gone", requestID: "complete-timestamp-negative", podGone: -1, deviceReleased: conformanceAdmissionNow},
		{name: "device release before pod gone", requestID: "complete-timestamp-order", podGone: conformanceAdmissionNow, deviceReleased: conformanceAdmissionNow - 1},
		{name: "future device release", requestID: "complete-timestamp-future", podGone: conformanceAdmissionNow, deviceReleased: conformanceAdmissionNow + 1},
	}
	for _, testCase := range cases {
		evidence := valid
		evidence.PodGoneAtMillis = testCase.podGone
		evidence.DeviceReleasedAtMillis = testCase.deviceReleased
		rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
			LeaseID:          active.Lease.ID,
			RequestID:        testCase.requestID,
			TerminalEvidence: &evidence,
		}, "observer-token")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s complete = %d %s, want 400", testCase.name, rec.Code, rec.Body.String())
		}
		if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeInvalidTerminalEvidence {
			t.Fatalf("%s complete code = %q, want %q", testCase.name, body.Code, ErrorCodeInvalidTerminalEvidence)
		}
	}
	if store.Revision() != revision {
		t.Fatalf("invalid timestamp evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	assertConformanceLeaseActive(t, store, active.Lease.ID)
}

func TestActiveConformanceAdmissionRejectsStaleEvidence(t *testing.T) {
	now := conformanceAdmissionNow
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableCardSource{cards: []model.Card{conformanceAdmissionCard()}}
	handler, err := NewActiveHandler(Config{
		Store:                store,
		Gate:                 reconcile.Gate{MarginMiB: 128, MaxAgeMillis: 1000},
		Cards:                source,
		Callers:              activeOwnerObserverCallers(),
		EvidenceMaxAgeMillis: 100,
		Now:                  func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("NewActiveHandler: %v", err)
	}
	pod := conformanceAdmissionPod("pod-stale-evidence")
	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod: pod, CardID: "card-a", Node: "node-a", RequestID: "reserve-stale-evidence",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve = %d %s", rec.Code, rec.Body.String())
	}
	var reserved LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reserved); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/activate", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "activate-stale-evidence",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("activate = %d %s", rec.Code, rec.Body.String())
	}
	revision := store.Revision()
	now = conformanceAdmissionNow + 200
	evidence := lease.TerminalEvidence{
		PodGone: true, DeviceReleased: true,
		ObservedAtMillis: conformanceAdmissionNow + 99, PodGoneAtMillis: conformanceAdmissionNow,
		DeviceReleasedAtMillis: conformanceAdmissionNow + 99,
		LeaseID:                reserved.Lease.ID, PodUID: pod.PodUID, CardID: "card-a", Node: "node-a",
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-stale-evidence", TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale evidence complete = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeTerminalEvidenceRequired {
		t.Fatalf("stale evidence code = %q, want %q", body.Code, ErrorCodeTerminalEvidenceRequired)
	}
	if store.Revision() != revision {
		t.Fatalf("stale evidence changed revision to %d, want %d", store.Revision(), revision)
	}
	activeCurrent, ok := store.Manager().Get(reserved.Lease.ID)
	if !ok || activeCurrent.State != model.LeaseActive || activeCurrent.EndMillis != 0 {
		t.Fatalf("stale evidence mutated lease: %+v ok=%v", activeCurrent, ok)
	}
	evidence.DeviceReleasedAtMillis = conformanceAdmissionNow + 100
	evidence.ObservedAtMillis = evidence.DeviceReleasedAtMillis
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: reserved.Lease.ID, RequestID: "complete-fresh-evidence", TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh boundary evidence complete = %d %s", rec.Code, rec.Body.String())
	}
}

func TestActiveConformanceAdmissionObserverAuthorization(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	podID := "pod-observer"
	active := reserveConformanceAdmissionLease(t, handler, podID)
	podUID := conformanceAdmissionPod(podID).PodUID
	evidence := conformanceAdmissionEvidence(active.Lease.ID, podUID, conformanceAdmissionNow)
	revision := store.Revision()

	rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-owner", TerminalEvidence: &evidence,
	}, "owner-token")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("owner-attested complete = %d %s, want 403", rec.Code, rec.Body.String())
	}
	if store.Revision() != revision {
		t.Fatalf("owner-attested complete changed revision to %d, want %d", store.Revision(), revision)
	}
	assertConformanceLeaseActive(t, store, active.Lease.ID)

	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-observer", TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("observer complete = %d %s", rec.Code, rec.Body.String())
	}
	var completed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Lease.State != string(model.LeaseReleased) {
		t.Fatalf("observer completed lease = %+v, want released", completed.Lease)
	}
	expected := evidence
	expected.ObservedBy = "observer"
	stored, ok := store.TerminalEvidenceFor(active.Lease.ID)
	if !ok || stored != expected {
		t.Fatalf("stored evidence = %+v ok=%v, want %+v", stored, ok, expected)
	}
}

func TestActiveConformanceAdmissionTerminalReplay(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	podID := "pod-terminal-replay"
	active := reserveConformanceAdmissionLease(t, handler, podID)
	podUID := conformanceAdmissionPod(podID).PodUID
	evidence := conformanceAdmissionEvidence(active.Lease.ID, podUID, conformanceAdmissionNow)
	request := LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-replay", TerminalEvidence: &evidence,
	}

	rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", request, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("first complete = %d %s", rec.Code, rec.Body.String())
	}
	var completed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Lease.State != string(model.LeaseReleased) || completed.Lease.EndMillis != conformanceAdmissionNow {
		t.Fatalf("completed lease = %+v", completed.Lease)
	}
	revision := store.Revision()

	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", request, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("replayed complete = %d %s", rec.Code, rec.Body.String())
	}
	var replayed LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if !replayed.Replayed || replayed.Lease.ID != active.Lease.ID ||
		replayed.Lease.State != string(model.LeaseReleased) ||
		replayed.Lease.EndMillis != conformanceAdmissionNow {
		t.Fatalf("replayed completion = %+v, want same terminal lease", replayed)
	}
	if store.Revision() != revision {
		t.Fatalf("terminal replay changed revision to %d, want %d", store.Revision(), revision)
	}

	altered := evidence
	altered.PodGoneAtMillis = conformanceAdmissionNow - 1
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-replay", TerminalEvidence: &altered,
	}, "observer-token")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("altered replay = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if body := decodeErrorResponse(t, rec.Body.Bytes()); body.Code != ErrorCodeInvalidTerminalEvidence {
		t.Fatalf("altered replay code = %q, want %q", body.Code, ErrorCodeInvalidTerminalEvidence)
	}
	stored, ok := store.TerminalEvidenceFor(active.Lease.ID)
	if !ok || stored.ObservedAtMillis != conformanceAdmissionNow {
		t.Fatalf("stored evidence changed after altered replay: %+v ok=%v", stored, ok)
	}
}

func TestActiveConformanceAdmissionDuplicateCompletionRejected(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	podID := "pod-duplicate-completion"
	active := reserveConformanceAdmissionLease(t, handler, podID)
	podUID := conformanceAdmissionPod(podID).PodUID
	evidence := conformanceAdmissionEvidence(active.Lease.ID, podUID, conformanceAdmissionNow)

	rec := doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: active.Lease.ID, RequestID: "complete-once", TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("first complete = %d %s", rec.Code, rec.Body.String())
	}
	revision := store.Revision()

	for _, testCase := range []struct {
		name      string
		requestID string
	}{
		{name: "without request id", requestID: ""},
		{name: "with new request id", requestID: "complete-duplicate"},
	} {
		request := LeaseIDRequest{LeaseID: active.Lease.ID, RequestID: testCase.requestID}
		if testCase.requestID != "" {
			request.TerminalEvidence = &evidence
		}
		rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", request, "observer-token")
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s complete = %d %s, want 409", testCase.name, rec.Code, rec.Body.String())
		}
	}
	if store.Revision() != revision {
		t.Fatalf("duplicate completion changed revision to %d, want %d", store.Revision(), revision)
	}
	current, ok := store.Manager().Get(active.Lease.ID)
	if !ok || current.State != model.LeaseReleased || current.EndMillis != conformanceAdmissionNow {
		t.Fatalf("lease after duplicate completion = %+v ok=%v", current, ok)
	}
	stored, ok := store.TerminalEvidenceFor(active.Lease.ID)
	if !ok || stored.PodGone != true || stored.DeviceReleased != true ||
		stored.ObservedAtMillis != conformanceAdmissionNow {
		t.Fatalf("stored evidence after duplicate completion = %+v ok=%v", stored, ok)
	}
}

func TestActiveConformanceAdmissionCapacityReturnedOnce(t *testing.T) {
	handler, store, _ := newConformanceAdmissionHandler(t)
	podID := "pod-capacity-first"
	first := reserveConformanceAdmissionLease(t, handler, podID)

	rec := doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod: conformanceAdmissionPod("pod-capacity-blocked"), CardID: "card-a", Node: "node-a",
		RequestID: "reserve-blocked",
	}, "owner-token")
	if rec.Code != http.StatusConflict {
		t.Fatalf("reserve while active = %d %s, want 409", rec.Code, rec.Body.String())
	}

	evidence := conformanceAdmissionEvidence(first.Lease.ID, conformanceAdmissionPod(podID).PodUID, conformanceAdmissionNow)
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: first.Lease.ID, RequestID: "complete-first", TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("complete first = %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, handler.Mux(), http.MethodPost, "/complete", LeaseIDRequest{
		LeaseID: first.Lease.ID, RequestID: "complete-first-again", TerminalEvidence: &evidence,
	}, "observer-token")
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate complete = %d %s, want 409", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod: conformanceAdmissionPod("pod-capacity-second"), CardID: "card-a", Node: "node-a",
		RequestID: "reserve-second",
	}, "owner-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve after capacity return = %d %s", rec.Code, rec.Body.String())
	}
	var second LeaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.Lease.ID == first.Lease.ID || second.Lease.State != string(model.LeasePending) {
		t.Fatalf("second lease = %+v, want distinct pending lease", second.Lease)
	}

	rec = doJSON(t, handler.Mux(), http.MethodPost, "/reserve", AdmitRequest{
		Pod: conformanceAdmissionPod("pod-capacity-third"), CardID: "card-a", Node: "node-a",
		RequestID: "reserve-third",
	}, "owner-token")
	if rec.Code != http.StatusConflict {
		t.Fatalf("reserve beyond returned capacity = %d %s, want 409", rec.Code, rec.Body.String())
	}

	leases := store.Manager().List()
	live := 0
	terminal := 0
	for _, current := range leases {
		switch current.State {
		case model.LeasePending, model.LeaseActive:
			live++
		case model.LeaseReleased, model.LeaseExpired, model.LeaseFailed:
			terminal++
		}
	}
	if live != 1 || terminal != 1 || len(leases) != 2 {
		t.Fatalf("leases after capacity return = %+v, want one live and one terminal", leases)
	}
}
