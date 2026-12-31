package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
)

func TestRunValidatesRequiredFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "no mode", want: "-admission-url or -webhook-listen is required"},
		{name: "controller without card", args: []string{"-admission-url", "http://127.0.0.1:1"}, want: "-card is required"},
		{name: "multi-card controller without card", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-multi-card", "-kubeconfig", filepath.Join("missing", "kubeconfig"),
		}, want: "build Kubernetes config"},
		{name: "multi-card webhook without scheduler name", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem", "-multi-card",
		}, want: "requires -webhook-scheduler-name"},
		{name: "multi-card empty claim driver", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-multi-card", "-claim-driver", "",
		}, want: "must be non-empty"},
		{name: "multi-card invalid claim prefix", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-multi-card", "-claim-prefix", "Bad_Prefix",
		}, want: "-claim-prefix must be a DNS label"},
		{name: "multi-card webhook missing TLS files", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", filepath.Join("missing", "tls.crt"),
			"-webhook-key", filepath.Join("missing", "tls.key"), "-webhook-scheduler-name", "gpu-reconcile-scheduler", "-multi-card",
		}, want: "webhook TLS certificate"},
		{name: "webhook without tls certificate", args: []string{"-webhook-listen", "127.0.0.1:0"}, want: "-webhook-cert"},
		{name: "webhook without tls key", args: []string{"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem"}, want: "-webhook-key"},
		{name: "retry base exceeds max", args: []string{"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-retry-base", "2s", "-retry-max", "1s"}, want: "-retry-base"},
		{name: "once with webhook", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-once",
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
		}, want: "-once cannot be combined"},
		{name: "negative unscheduled timeout", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-unscheduled-timeout=-1s",
		}, want: "-unscheduled-timeout must be >= 0"},
		{name: "sub-millisecond unscheduled timeout", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-unscheduled-timeout=1ns",
		}, want: "at least 1ms"},
		{name: "unscheduled timeout in webhook-only mode", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
			"-unscheduled-timeout=1s",
		}, want: "requires controller mode"},
		{name: "scheduler name without webhook", args: []string{
			"-admission-url", "http://127.0.0.1:1", "-card", "card-a", "-webhook-scheduler-name", "gpu-reconcile-scheduler",
		}, want: "-webhook-scheduler-name requires -webhook-listen"},
		{name: "malformed exemption label", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
			"-webhook-scheduler-name", "gpu-reconcile-scheduler", "-webhook-exemption-label", "missing-value",
		}, want: "key=value"},
		{name: "exemption label without scheduler name", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
			"-webhook-exemption-label", "gpu-reconcile/scheduler-exempt=true",
		}, want: "-webhook-exemption-label requires -webhook-scheduler-name"},
		{name: "empty exempt namespace entry", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
			"-webhook-scheduler-name", "gpu-reconcile-scheduler", "-webhook-exempt-namespaces", "kube-system,,monitoring",
		}, want: "-webhook-exempt-namespaces must be a comma-separated list"},
		{name: "invalid exempt namespace name", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
			"-webhook-scheduler-name", "gpu-reconcile-scheduler", "-webhook-exempt-namespaces", "Bad_Namespace",
		}, want: "-webhook-exempt-namespaces namespace"},
		{name: "exempt namespaces without scheduler name", args: []string{
			"-webhook-listen", "127.0.0.1:0", "-webhook-cert", "cert.pem", "-webhook-key", "key.pem",
			"-webhook-exempt-namespaces", "kube-system",
		}, want: "-webhook-exempt-namespaces requires -webhook-scheduler-name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := run(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run(%v) error = %v, want substring %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestServeWebhookRejectsMissingTLSFiles(t *testing.T) {
	dir := t.TempDir()
	err := serveWebhook(context.Background(), "127.0.0.1:0", filepath.Join(dir, "missing.crt"), filepath.Join(dir, "missing.key"))
	if err == nil || !strings.Contains(err.Error(), "webhook TLS certificate") {
		t.Fatalf("serveWebhook error = %v, want TLS certificate error", err)
	}
}

func TestConvertPodRejectsInvalidGPUAnnotations(t *testing.T) {
	pod := gatedGPUPod("gpu-pod", "uid-convert")
	pod.Annotations["gpu-reconcile/slices"] = "-1"
	if _, err := convertPod(pod); err == nil {
		t.Fatal("convertPod accepted a negative slices annotation")
	}
}

func TestGateControllerReadinessAndMetricsEndpoints(t *testing.T) {
	registry := metrics.New()
	tracker := newReadinessTracker(registry)
	metricsMux := newGateMetricsMux(registry, tracker.isReady)
	for _, path := range []string{"/healthz", "/metrics"} {
		rec := httptest.NewRecorder()
		metricsMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	metricsMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz before reconcile status = %d, want 503", rec.Code)
	}
	tracker.set(true)
	rec = httptest.NewRecorder()
	metricsMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /readyz after reconcile status = %d, want 200", rec.Code)
	}
	var out strings.Builder
	if err := registry.WritePrometheus(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "lease_gate_controller_ready 1") {
		t.Fatalf("metrics missing ready gauge:\n%s", out.String())
	}

	webhookMux := newWebhookMuxWithConfig(webhookConfig{})
	for _, path := range []string{"/healthz", "/readyz"} {
		webhookRec := httptest.NewRecorder()
		webhookMux.ServeHTTP(webhookRec, httptest.NewRequest(http.MethodGet, path, nil))
		if webhookRec.Code != http.StatusOK {
			t.Fatalf("webhook GET %s status = %d, want 200", path, webhookRec.Code)
		}
	}
}

func TestStartGateMetricsServesProbesAndShutsDown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := metrics.New()
	tracker := newReadinessTracker(registry)
	addr, errCh, err := startGateMetrics(ctx, "127.0.0.1:0", registry, tracker.isReady)
	if err != nil {
		t.Fatalf("startGateMetrics: %v", err)
	}
	tracker.set(true)
	response, err := http.Get("http://" + addr.String() + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /readyz status = %d, want 200", response.StatusCode)
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("metrics server shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("metrics server did not stop after context cancellation")
	}
}
