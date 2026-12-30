package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const (
	logicalStartMillis int64 = 1_000_000

	primaryCardID   = "card-a"
	secondaryCardID = "card-b"
	nodeID          = "node-a"

	cardSliceCount              = 1
	cardMemoryMiB         int64 = 1_024
	cardMeasuredFreeMiB         = 1_024
	podSliceCount               = 1
	podMemoryMiB          int64 = 512
	gateMarginMiB         int64 = 128
	telemetryMaxAgeMillis int64 = 1_000

	ownerCallerName     = "owner"
	observerCallerName  = "observer"
	readerCallerName    = "reader"
	ownerCallerToken    = "fault-owner"
	observerCallerToken = "fault-observer"
	readerCallerToken   = "fault-reader"

	evidenceReason = "active-faults terminal evidence"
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

func (clock *fakeClock) set(nowMillis int64) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.nowMillis = nowMillis
}

type staticCardSource struct {
	cardIDs []string
}

func newStaticCardSource(cardIDs ...string) *staticCardSource {
	return &staticCardSource{cardIDs: append([]string(nil), cardIDs...)}
}

func (source *staticCardSource) Cards(nowMillis int64) ([]model.Card, error) {
	cards := make([]model.Card, 0, len(source.cardIDs))
	for _, cardID := range source.cardIDs {
		cards = append(cards, model.Card{
			ID:                      cardID,
			Node:                    nodeID,
			Form:                    model.FormTimeSlice,
			SliceCount:              cardSliceCount,
			UsedSlices:              0,
			MeasuredUsedSlices:      0,
			MeasuredSliceKnown:      true,
			MemoryMiB:               cardMemoryMiB,
			DeclaredFreeMiB:         cardMemoryMiB,
			DeclaredKnown:           true,
			DeclaredSampledAtMillis: nowMillis,
			MeasuredFreeMiB:         cardMeasuredFreeMiB,
			MeasuredUsedMiB:         0,
			MeasuredAtMillis:        nowMillis,
		})
	}
	return cards, nil
}

func experimentCallers() []admission.Caller {
	return []admission.Caller{
		{Name: ownerCallerName, Token: ownerCallerToken},
		{Name: observerCallerName, Token: observerCallerToken, EvidenceObserver: true},
		{Name: readerCallerName, Token: readerCallerToken, ReadOnly: true},
	}
}

func experimentGate() reconcile.Gate {
	return reconcile.Gate{
		MarginMiB:    gateMarginMiB,
		MaxAgeMillis: telemetryMaxAgeMillis,
	}
}

type admissionEnvironment struct {
	directory   string
	journalPath string
	store       *lease.Store
	mux         *http.ServeMux
	clock       *fakeClock
}

func newAdmissionEnvironment(clock *fakeClock, source *staticCardSource) (*admissionEnvironment, error) {
	directory, err := os.MkdirTemp("", "active-faults-")
	if err != nil {
		return nil, fmt.Errorf("create temporary journal directory: %w", err)
	}
	environment, err := openAdmissionEnvironment(clock, source, directory, filepath.Join(directory, "leases.json"))
	if err != nil {
		_ = os.RemoveAll(directory)
		return nil, err
	}
	return environment, nil
}

func openAdmissionEnvironment(clock *fakeClock, source *staticCardSource, directory, journalPath string) (*admissionEnvironment, error) {
	store, err := lease.OpenActiveStore(journalPath)
	if err != nil {
		return nil, fmt.Errorf("open active lease journal: %w", err)
	}
	handler, err := admission.NewActiveHandler(admission.Config{
		Store:                store,
		Gate:                 experimentGate(),
		Checker:              feasibility.Checker{},
		Cards:                source,
		Callers:              experimentCallers(),
		EvidenceMaxAgeMillis: lease.DefaultEvidenceMaxAgeMillis,
		Now:                  clock.Now,
		Ready:                func() error { return store.CheckWritableWithin(25 * time.Millisecond) },
	})
	if err != nil {
		return nil, fmt.Errorf("create active admission handler: %w", err)
	}
	return &admissionEnvironment{
		directory:   directory,
		journalPath: journalPath,
		store:       store,
		mux:         handler.Mux(),
		clock:       clock,
	}, nil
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

func fetchStatus(environment *admissionEnvironment, token string) (admission.StatusResponse, error) {
	response, err := sendAdmissionRequest(environment.mux, http.MethodGet, "/status", nil, token)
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

func terminalEvidence(leaseID, podUID, cardID string, nowMillis int64) lease.TerminalEvidence {
	return lease.TerminalEvidence{
		PodGone:                true,
		DeviceReleased:         true,
		ObservedAtMillis:       nowMillis,
		PodGoneAtMillis:        nowMillis,
		DeviceReleasedAtMillis: nowMillis,
		LeaseID:                leaseID,
		PodUID:                 podUID,
		CardID:                 cardID,
		Node:                   nodeID,
		Reason:                 evidenceReason,
	}
}

func createActiveLease(environment *admissionEnvironment, podID, podUID, cardID, requestID string) (string, error) {
	response, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/reserve", admission.AdmitRequest{
		Pod:       protocol.Pod{ID: podID, Slices: podSliceCount, MemoryMiB: podMemoryMiB},
		CardID:    cardID,
		Node:      nodeID,
		RequestID: requestID,
	}, ownerCallerToken)
	if err != nil {
		return "", err
	}
	if response.statusCode != http.StatusOK {
		return "", fmt.Errorf("reserve %s returned %d: %s", podID, response.statusCode, string(response.body))
	}
	reserved, err := decodeLeaseResponse(response)
	if err != nil {
		return "", err
	}
	if reserved.Lease.ID == "" || reserved.Lease.State != string(model.LeasePending) {
		return "", fmt.Errorf("reserve %s returned lease id %q state %q", podID, reserved.Lease.ID, reserved.Lease.State)
	}
	bindResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/bind", admission.BindRequest{
		LeaseID: reserved.Lease.ID,
		PodUID:  podUID,
	}, ownerCallerToken)
	if err != nil {
		return "", err
	}
	if bindResponse.statusCode != http.StatusOK {
		return "", fmt.Errorf("bind %s returned %d: %s", reserved.Lease.ID, bindResponse.statusCode, string(bindResponse.body))
	}
	bound, err := decodeLeaseResponse(bindResponse)
	if err != nil {
		return "", err
	}
	if bound.Lease.PodUID != podUID || bound.Lease.State != string(model.LeasePending) {
		return "", fmt.Errorf("bind %s returned pod_uid %q state %q", reserved.Lease.ID, bound.Lease.PodUID, bound.Lease.State)
	}
	activateResponse, err := sendAdmissionRequest(environment.mux, http.MethodPost, "/activate", admission.LeaseIDRequest{LeaseID: reserved.Lease.ID}, ownerCallerToken)
	if err != nil {
		return "", err
	}
	if activateResponse.statusCode != http.StatusOK {
		return "", fmt.Errorf("activate %s returned %d: %s", reserved.Lease.ID, activateResponse.statusCode, string(activateResponse.body))
	}
	activated, err := decodeLeaseResponse(activateResponse)
	if err != nil {
		return "", err
	}
	if activated.Lease.State != string(model.LeaseActive) {
		return "", fmt.Errorf("activate %s returned state %q", reserved.Lease.ID, activated.Lease.State)
	}
	return reserved.Lease.ID, nil
}

func terminalizeLease(environment *admissionEnvironment, leaseID, podUID, cardID, path string, nowMillis int64) (admissionHTTPResponse, error) {
	evidence := terminalEvidence(leaseID, podUID, cardID, nowMillis)
	return sendAdmissionRequest(environment.mux, http.MethodPost, path, admission.LeaseIDRequest{
		LeaseID:          leaseID,
		TerminalEvidence: &evidence,
	}, observerCallerToken)
}

func leaseIDNumber(id string) (int, bool) {
	const prefix = "lease-"
	if !strings.HasPrefix(id, prefix) {
		return 0, false
	}
	suffix := strings.TrimPrefix(id, prefix)
	if suffix == "" {
		return 0, false
	}
	for _, character := range suffix {
		if character < '0' || character > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(suffix)
	if err != nil || value < 1 {
		return 0, false
	}
	return value, true
}

func copyRegularFiles(sourceDirectory, destinationDirectory string) error {
	if err := os.MkdirAll(destinationDirectory, 0o755); err != nil {
		return fmt.Errorf("create copy directory: %w", err)
	}
	entries, err := os.ReadDir(sourceDirectory)
	if err != nil {
		return fmt.Errorf("read source directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(sourceDirectory, entry.Name()))
		if err != nil {
			return fmt.Errorf("read %s: %w", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(destinationDirectory, entry.Name()), data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", entry.Name(), err)
		}
	}
	return nil
}
