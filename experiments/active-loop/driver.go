package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	experimentSeed        int64 = 20261231
	trialsPerScenario           = 5
	concurrencyPodCount         = 8
	logicalStartMillis    int64 = 1_000_000
	logicalTickMillis     int64 = 1_000
	idleAfterMillis       int64 = 3_000
	gateMarginMiB         int64 = 128
	telemetryMaxAgeMillis int64 = 1_000

	cardID                    = "card-a"
	nodeID                    = "node-a"
	cardSliceCount            = 2
	cardMemoryMiB       int64 = 2_048
	cardMeasuredFreeMiB       = 2_048
	cardMeasuredUsedMiB       = 0
	podSliceCount             = 1
	podMemoryMiB        int64 = 1_536

	ownerCallerName     = "owner"
	observerCallerName  = "observer"
	readerCallerName    = "reader"
	ownerCallerToken    = "owner-token"
	observerCallerToken = "observer-token"
	readerCallerToken   = "reader-token"

	// Matched-control settings for the two arms. Freshness, fresh activation,
	// named callers, and evidence maximum age are aligned so the timer and
	// evidence arms differ only in terminal evidence policy and the active
	// identity policy that supports it. The summary reports both arms and the
	// remaining difference so the comparison cannot silently drift.
	timerArmRequireFreshness           = true
	timerArmRequireFreshActivation     = true
	timerArmNamedCallers               = true
	timerArmRequireTerminalEvidence    = false
	timerArmActiveIdentityPolicy       = false
	evidenceArmRequireFreshness        = true
	evidenceArmRequireFreshActivation  = true
	evidenceArmNamedCallers            = true
	evidenceArmRequireTerminalEvidence = true
	evidenceArmActiveIdentityPolicy    = true
)

type fakeClock struct {
	mutex     sync.Mutex
	nowMillis int64
}

func newFakeClock(startMillis int64) *fakeClock {
	return &fakeClock{nowMillis: startMillis}
}

func (clock *fakeClock) Now() int64 {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	return clock.nowMillis
}

func (clock *fakeClock) Set(nowMillis int64) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.nowMillis = nowMillis
}

type deterministicCardSource struct {
	mutex                sync.Mutex
	measuredOffsetMillis int64
	unavailable          bool
}

func newDeterministicCardSource() *deterministicCardSource {
	return &deterministicCardSource{}
}

func (source *deterministicCardSource) SetMeasuredOffset(offsetMillis int64) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.measuredOffsetMillis = offsetMillis
}

func (source *deterministicCardSource) SetUnavailable(unavailable bool) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.unavailable = unavailable
}

func (source *deterministicCardSource) Cards(nowMillis int64) ([]model.Card, error) {
	source.mutex.Lock()
	offset := source.measuredOffsetMillis
	unavailable := source.unavailable
	source.mutex.Unlock()
	if unavailable {
		return nil, fmt.Errorf("card source unavailable")
	}
	return []model.Card{{
		ID:                 cardID,
		Node:               nodeID,
		Form:               model.FormTimeSlice,
		SliceCount:         cardSliceCount,
		UsedSlices:         0,
		MeasuredUsedSlices: 0,
		MeasuredSliceKnown: true,
		MemoryMiB:          cardMemoryMiB,
		DeclaredFreeMiB:    cardMemoryMiB,
		DeclaredKnown:      true,
		DeclaredSource:     model.DeclaredSourceStaticCapacity,
		MeasuredFreeMiB:    cardMeasuredFreeMiB,
		MeasuredUsedMiB:    cardMeasuredUsedMiB,
		MeasuredAtMillis:   nowMillis + offset,
	}}, nil
}

type admissionEnvironment struct {
	directory   string
	journalPath string
	store       *lease.Store
	handler     *admission.Handler
	mux         *http.ServeMux
	source      *deterministicCardSource
	clock       *fakeClock
}

func newActiveAdmissionEnvironment(clock *fakeClock, source *deterministicCardSource) (*admissionEnvironment, error) {
	directory, journalPath, err := prepareJournalDirectory()
	if err != nil {
		return nil, err
	}
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		return nil, fmt.Errorf("open lease journal: %w", err)
	}
	handler, err := newActiveAdmissionHandler(store, clock, source)
	if err != nil {
		return nil, err
	}
	return &admissionEnvironment{
		directory:   directory,
		journalPath: journalPath,
		store:       store,
		handler:     handler,
		mux:         handler.Mux(),
		source:      source,
		clock:       clock,
	}, nil
}

func newTimerOnlyAdmissionEnvironment(clock *fakeClock, source *deterministicCardSource) (*admissionEnvironment, error) {
	directory, journalPath, err := prepareJournalDirectory()
	if err != nil {
		return nil, err
	}
	store, err := lease.OpenStore(journalPath)
	if err != nil {
		return nil, fmt.Errorf("open lease journal: %w", err)
	}
	// Explicit experiment baseline: release evidence is disabled and the idle
	// timer may expire active leases. Production serve and the active handler
	// force the evidence requirement. Freshness, fresh activation, named
	// callers, and the evidence maximum age are aligned with the active arm so
	// the comparison isolates evidence-gated release; the active identity
	// policy stays disabled because it is part of the evidence rules.
	if err := store.SetRequireTerminalEvidence(false); err != nil {
		return nil, fmt.Errorf("set timer baseline evidence policy: %w", err)
	}
	callers := deterministicCallers()
	if !timerArmNamedCallers || len(callers) == 0 {
		return nil, fmt.Errorf("timer baseline requires named callers")
	}
	handler, err := admission.NewHandler(admission.Config{
		Store:                   store,
		Gate:                    deterministicGate(),
		Checker:                 feasibility.Checker{},
		Cards:                   source,
		RequireFreshness:        timerArmRequireFreshness,
		RequireFreshActivation:  timerArmRequireFreshActivation,
		RequireTerminalEvidence: timerArmRequireTerminalEvidence,
		EvidenceMaxAgeMillis:    lease.DefaultEvidenceMaxAgeMillis,
		Callers:                 callers,
		Now:                     clock.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("create timer baseline handler: %w", err)
	}
	return &admissionEnvironment{
		directory:   directory,
		journalPath: journalPath,
		store:       store,
		handler:     handler,
		mux:         handler.Mux(),
		source:      source,
		clock:       clock,
	}, nil
}

func newActiveAdmissionHandler(store *lease.Store, clock *fakeClock, source *deterministicCardSource) (*admission.Handler, error) {
	callers := deterministicCallers()
	if !evidenceArmNamedCallers || len(callers) == 0 {
		return nil, fmt.Errorf("active arm requires named callers")
	}
	handler, err := admission.NewActiveHandler(admission.Config{
		Store:                   store,
		Gate:                    deterministicGate(),
		Checker:                 feasibility.Checker{},
		Cards:                   source,
		RequireFreshness:        evidenceArmRequireFreshness,
		RequireFreshActivation:  evidenceArmRequireFreshActivation,
		RequireTerminalEvidence: evidenceArmRequireTerminalEvidence,
		Callers:                 callers,
		EvidenceMaxAgeMillis:    lease.DefaultEvidenceMaxAgeMillis,
		Now:                     clock.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("create active admission handler: %w", err)
	}
	return handler, nil
}

func deterministicGate() reconcile.Gate {
	return reconcile.Gate{
		MarginMiB:    gateMarginMiB,
		MaxAgeMillis: telemetryMaxAgeMillis,
	}
}

func deterministicCallers() []admission.Caller {
	return []admission.Caller{
		{Name: ownerCallerName, Token: ownerCallerToken},
		{Name: observerCallerName, Token: observerCallerToken, EvidenceObserver: true},
		{Name: readerCallerName, Token: readerCallerToken, ReadOnly: true},
	}
}

func prepareJournalDirectory() (string, string, error) {
	directory, err := os.MkdirTemp("", "active-loop-")
	if err != nil {
		return "", "", fmt.Errorf("create temporary journal directory: %w", err)
	}
	return directory, filepath.Join(directory, "leases.json"), nil
}

func (environment *admissionEnvironment) close() {
	if environment != nil && environment.directory != "" {
		_ = os.RemoveAll(environment.directory)
	}
}

type admissionHTTPResponse struct {
	statusCode int
	body       []byte
}

func sendAdmissionRequest(mux *http.ServeMux, method, path string, requestBody any, token string) (admissionHTTPResponse, error) {
	var reader *bytes.Reader
	if requestBody == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return admissionHTTPResponse{}, fmt.Errorf("encode %s %s request: %w", method, path, err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	return admissionHTTPResponse{statusCode: recorder.Code, body: recorder.Body.Bytes()}, nil
}

func decodeLeaseResponse(response admissionHTTPResponse) (admission.LeaseResponse, error) {
	var decoded admission.LeaseResponse
	if err := json.Unmarshal(response.body, &decoded); err != nil {
		return admission.LeaseResponse{}, fmt.Errorf("decode lease response (status %d): %w", response.statusCode, err)
	}
	return decoded, nil
}

func decodeErrorResponse(response admissionHTTPResponse) (admission.ErrorResponse, error) {
	var decoded admission.ErrorResponse
	if err := json.Unmarshal(response.body, &decoded); err != nil {
		return admission.ErrorResponse{}, fmt.Errorf("decode error response (status %d): %w", response.statusCode, err)
	}
	return decoded, nil
}

func responseContains(response admissionHTTPResponse, fragment string) bool {
	return strings.Contains(string(response.body), fragment)
}

func fetchStatus(mux *http.ServeMux, token string) (admission.StatusResponse, error) {
	response, err := sendAdmissionRequest(mux, http.MethodGet, "/status", nil, token)
	if err != nil {
		return admission.StatusResponse{}, err
	}
	if response.statusCode != http.StatusOK {
		return admission.StatusResponse{}, fmt.Errorf("status request returned %d: %s", response.statusCode, string(response.body))
	}
	var decoded admission.StatusResponse
	if err := json.Unmarshal(response.body, &decoded); err != nil {
		return admission.StatusResponse{}, fmt.Errorf("decode status response: %w", err)
	}
	return decoded, nil
}

type closedLoopLease struct {
	leaseID          string
	podID            string
	podUID           string
	activationMillis int64
}

func reservePendingLease(environment *admissionEnvironment, podID, requestPrefix string) (closedLoopLease, error) {
	return reservePendingLeaseWithRequest(environment, podID, podSliceCount, podMemoryMiB, requestPrefix)
}

func reservePendingLeaseWithRequest(environment *admissionEnvironment, podID string, slices int, memoryMiB int64, requestPrefix string) (closedLoopLease, error) {
	response, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod: protocol.Pod{
			ID:        podID,
			Slices:    slices,
			MemoryMiB: memoryMiB,
		},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: requestPrefix + "-reserve",
	}, ownerCallerToken)
	if err != nil {
		return closedLoopLease{}, err
	}
	if response.statusCode != http.StatusOK {
		return closedLoopLease{}, fmt.Errorf("reserve %s returned %d: %s", podID, response.statusCode, string(response.body))
	}
	reservation, err := decodeLeaseResponse(response)
	if err != nil {
		return closedLoopLease{}, err
	}
	if reservation.Lease.State != string(model.LeasePending) {
		return closedLoopLease{}, fmt.Errorf("reserve %s state = %s, want pending", podID, reservation.Lease.State)
	}
	return closedLoopLease{leaseID: reservation.Lease.ID, podID: podID}, nil
}

func bindPendingLease(environment *admissionEnvironment, leaseID, podUID, requestPrefix string) error {
	response, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/bind", admission.BindRequest{
		LeaseID:   leaseID,
		PodUID:    podUID,
		RequestID: requestPrefix + "-bind",
	}, ownerCallerToken)
	if err != nil {
		return err
	}
	if response.statusCode != http.StatusOK {
		return fmt.Errorf("bind %s returned %d: %s", leaseID, response.statusCode, string(response.body))
	}
	return nil
}

func activatePendingLease(environment *admissionEnvironment, leaseID, requestPrefix string) (closedLoopLease, error) {
	response, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{
		LeaseID:   leaseID,
		RequestID: requestPrefix + "-activate",
	}, ownerCallerToken)
	if err != nil {
		return closedLoopLease{}, err
	}
	if response.statusCode != http.StatusOK {
		return closedLoopLease{}, fmt.Errorf("activate %s returned %d: %s", leaseID, response.statusCode, string(response.body))
	}
	activated, err := decodeLeaseResponse(response)
	if err != nil {
		return closedLoopLease{}, err
	}
	if activated.Lease.State != string(model.LeaseActive) {
		return closedLoopLease{}, fmt.Errorf("activate %s state = %s, want active", leaseID, activated.Lease.State)
	}
	podUID := activated.Lease.PodUID
	if podUID == "" {
		return closedLoopLease{}, fmt.Errorf("activate %s returned an empty pod_uid", leaseID)
	}
	return closedLoopLease{
		leaseID:          activated.Lease.ID,
		podID:            activated.Lease.PodID,
		podUID:           podUID,
		activationMillis: activated.Lease.ActivationMillis,
	}, nil
}

// bindAndActivateLease is the synthetic scheduler driver for the closed loop:
// reserve a pending lease, bind the Pod UID, and activate the lease. It is a
// deterministic stand-in for the kube-scheduler and lease-gate controller, not
// a real scheduler or kubelet observation.
func bindAndActivateLease(environment *admissionEnvironment, podID, podUID, requestPrefix string) (closedLoopLease, error) {
	return bindAndActivateLeaseWithRequest(environment, podID, podUID, podSliceCount, podMemoryMiB, requestPrefix)
}

func bindAndActivateLeaseWithRequest(environment *admissionEnvironment, podID, podUID string, slices int, memoryMiB int64, requestPrefix string) (closedLoopLease, error) {
	reserved, err := reservePendingLeaseWithRequest(environment, podID, slices, memoryMiB, requestPrefix)
	if err != nil {
		return closedLoopLease{}, err
	}
	if err := bindPendingLease(environment, reserved.leaseID, podUID, requestPrefix); err != nil {
		return closedLoopLease{}, err
	}
	activated, err := activatePendingLease(environment, reserved.leaseID, requestPrefix)
	if err != nil {
		return closedLoopLease{}, err
	}
	activated.podUID = podUID
	return activated, nil
}

// runTimerReclaimTick invokes the production idle-reclaim path at an explicit
// logical time. Using a supplied tick instead of a wall-clock goroutine keeps
// the experiment deterministic; both arms call the same store method.
func runTimerReclaimTick(store *lease.Store, nowMillis, idleAfterDurationMillis int64) (int, error) {
	expired, err := store.Reclaim(nowMillis, idleAfterDurationMillis)
	if err != nil {
		return 0, fmt.Errorf("timer reclaim at %d: %w", nowMillis, err)
	}
	return len(expired), nil
}

func requestComplete(mux *http.ServeMux, leaseID, requestID string, evidence *lease.TerminalEvidence, token string) (admissionHTTPResponse, error) {
	return sendAdmissionRequest(mux, http.MethodPost, "/complete", admission.LeaseIDRequest{
		LeaseID:          leaseID,
		RequestID:        requestID,
		TerminalEvidence: evidence,
	}, token)
}

func completeEvidence(leaseID, podUID string, observedAtMillis int64) lease.TerminalEvidence {
	return completeEvidenceAt(leaseID, podUID, observedAtMillis, observedAtMillis)
}

func completeEvidenceAt(leaseID, podUID string, podGoneAtMillis, deviceReleasedAtMillis int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       deviceReleasedAtMillis,
		PodGoneAtMillis:        podGoneAtMillis,
		DeviceReleasedAtMillis: deviceReleasedAtMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 cardID,
		Node:                   nodeID,
	}
}

type syntheticPodState struct {
	clock            *fakeClock
	deleted          bool
	observedAtMillis int64
}

func (state *syntheticPodState) Delete() int64 {
	state.deleted = true
	state.observedAtMillis = state.clock.Now()
	return state.observedAtMillis
}

func (state *syntheticPodState) Gone() bool {
	return state.deleted
}

type syntheticDeviceReleaseSource struct {
	clock            *fakeClock
	released         bool
	observedAtMillis int64
}

func (source *syntheticDeviceReleaseSource) Release() int64 {
	source.released = true
	source.observedAtMillis = source.clock.Now()
	return source.observedAtMillis
}

func (source *syntheticDeviceReleaseSource) Released() bool {
	return source.released
}

type syntheticObserver struct {
	podState     *syntheticPodState
	deviceSource *syntheticDeviceReleaseSource
}

func (observer *syntheticObserver) Evidence(leaseID, podUID string) (lease.TerminalEvidence, bool) {
	if !observer.podState.Gone() || !observer.deviceSource.Released() {
		return lease.TerminalEvidence{}, false
	}
	podGoneAtMillis := observer.podState.observedAtMillis
	deviceReleasedAtMillis := observer.deviceSource.observedAtMillis
	if deviceReleasedAtMillis < podGoneAtMillis {
		deviceReleasedAtMillis = podGoneAtMillis
	}
	return lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       deviceReleasedAtMillis,
		PodGoneAtMillis:        podGoneAtMillis,
		DeviceReleasedAtMillis: deviceReleasedAtMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 cardID,
		Node:                   nodeID,
	}, true
}

func isTerminalLeaseState(state model.LeaseState) bool {
	return state == model.LeaseReleased || state == model.LeaseExpired || state == model.LeaseFailed
}
