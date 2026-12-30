package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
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
	cardCount int
}

func newStaticCardSource(cardCount int) *staticCardSource {
	return &staticCardSource{cardCount: cardCount}
}

func (source *staticCardSource) Cards(nowMillis int64) ([]model.Card, error) {
	cards := make([]model.Card, 0, source.cardCount)
	for index := 0; index < source.cardCount; index++ {
		cards = append(cards, model.Card{
			ID:                      fmt.Sprintf("card-%d", index),
			Node:                    "node-a",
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

type loopbackEnvironment struct {
	directory   string
	journalPath string
	store       *lease.Store
	server      *httptest.Server
	client      *http.Client
	clock       *fakeClock
}

func startLoopbackEnvironment(clock *fakeClock, source *staticCardSource, directory, journalPath string) (*loopbackEnvironment, error) {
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
	})
	if err != nil {
		return nil, fmt.Errorf("create active admission handler: %w", err)
	}
	server := httptest.NewServer(handler.Mux())
	client := server.Client()
	client.Timeout = 30 * time.Second
	return &loopbackEnvironment{
		directory:   directory,
		journalPath: journalPath,
		store:       store,
		server:      server,
		client:      client,
		clock:       clock,
	}, nil
}

func createLoopbackEnvironment(clock *fakeClock, source *staticCardSource) (*loopbackEnvironment, error) {
	directory, err := os.MkdirTemp("", "active-load-")
	if err != nil {
		return nil, fmt.Errorf("create temporary journal directory: %w", err)
	}
	return startLoopbackEnvironment(clock, source, directory, filepath.Join(directory, "leases.json"))
}

func (environment *loopbackEnvironment) closeServer() {
	if environment == nil {
		return
	}
	if environment.server != nil {
		environment.server.Close()
		environment.server = nil
	}
	if environment.client != nil {
		environment.client.CloseIdleConnections()
	}
}

func (environment *loopbackEnvironment) removeDirectory() {
	if environment == nil || environment.directory == "" {
		return
	}
	_ = os.RemoveAll(environment.directory)
	environment.directory = ""
}

type httpResult struct {
	statusCode int
	body       []byte
	latency    time.Duration
	err        error
}

func (environment *loopbackEnvironment) request(method, path, token string, requestBody any) httpResult {
	var reader io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return httpResult{err: fmt.Errorf("encode %s %s request: %w", method, path, err)}
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, environment.server.URL+path, reader)
	if err != nil {
		return httpResult{err: fmt.Errorf("create %s %s request: %w", method, path, err)}
	}
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	started := time.Now()
	response, err := environment.client.Do(request)
	latency := time.Since(started)
	if err != nil {
		return httpResult{latency: latency, err: fmt.Errorf("%s %s: %w", method, path, err)}
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return httpResult{statusCode: response.StatusCode, latency: latency, err: fmt.Errorf("read %s %s response: %w", method, path, readErr)}
	}
	return httpResult{statusCode: response.StatusCode, body: body, latency: latency}
}

type latencyRecorder struct {
	mutex     sync.Mutex
	latencies []time.Duration
}

func (recorder *latencyRecorder) observe(duration time.Duration) {
	recorder.mutex.Lock()
	recorder.latencies = append(recorder.latencies, duration)
	recorder.mutex.Unlock()
}

func (recorder *latencyRecorder) snapshot() []time.Duration {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	return append([]time.Duration(nil), recorder.latencies...)
}

func percentileMillis(latencies []time.Duration, percentile float64) float64 {
	if len(latencies) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), latencies...)
	sort.Slice(sorted, func(left, right int) bool { return sorted[left] < sorted[right] })
	index := int(math.Ceil(float64(len(sorted))*percentile)) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return float64(sorted[index]) / float64(time.Millisecond)
}

func leaseResponseStatus(result httpResult) (admission.LeaseResponse, error) {
	var decoded admission.LeaseResponse
	if err := json.Unmarshal(result.body, &decoded); err != nil {
		return admission.LeaseResponse{}, fmt.Errorf("decode lease response (status %d): %w", result.statusCode, err)
	}
	return decoded, nil
}
