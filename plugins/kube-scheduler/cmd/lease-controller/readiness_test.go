package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
)

func TestLeaseControllerReadinessAndMetricsEndpoints(t *testing.T) {
	registry := metrics.New()
	tracker := newReadinessTracker(registry)
	mux := newMetricsMux(registry, tracker.isReady)

	for _, path := range []string{"/healthz", "/metrics"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s before cache sync status = %d, want 200", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz before cache sync status = %d, want 503", rec.Code)
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, "lease_controller_ready 0") {
		t.Fatalf("metrics before cache sync missing ready gauge 0:\n%s", text)
	}

	tracker.set(true)
	for _, path := range []string{"/healthz", "/readyz"} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s after cache sync status = %d, want 200", path, rec.Code)
		}
	}
	if text := leaseMetricsText(t, registry); !strings.Contains(text, "lease_controller_ready 1") {
		t.Fatalf("metrics after cache sync missing ready gauge 1:\n%s", text)
	}
}

func TestLeaseControllerReadinessConcurrentScrapes(t *testing.T) {
	registry := metrics.New()
	tracker := newReadinessTracker(registry)
	mux := newMetricsMux(registry, tracker.isReady)
	var waitGroup sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < 25; iteration++ {
				tracker.set((worker+iteration)%2 == 0)
				readyRecorder := httptest.NewRecorder()
				mux.ServeHTTP(readyRecorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
				if readyRecorder.Code != http.StatusOK && readyRecorder.Code != http.StatusServiceUnavailable {
					t.Errorf("GET /readyz status = %d, want 200 or 503", readyRecorder.Code)
					return
				}
				metricsRecorder := httptest.NewRecorder()
				mux.ServeHTTP(metricsRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
				if metricsRecorder.Code != http.StatusOK {
					t.Errorf("GET /metrics status = %d, want 200", metricsRecorder.Code)
					return
				}
			}
		}(worker)
	}
	waitGroup.Wait()
	tracker.set(true)
	if !tracker.isReady() {
		t.Fatal("tracker is not ready after concurrent updates")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /readyz after concurrent updates status = %d, want 200", rec.Code)
	}
}
