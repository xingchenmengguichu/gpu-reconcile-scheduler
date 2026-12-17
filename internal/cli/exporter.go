package cli

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/exporter"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/telemetry"
)

func runExporter(args []string, stdout, stderr io.Writer) int {
	_ = stdout
	fs := flag.NewFlagSet("exporter", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", ":9090", "listen address")
	interval := fs.Duration("interval", 5*time.Second, "scenario interval or snapshot reload interval")
	source := fs.String("source", "scenario", "metric source: scenario or file")
	snapshot := fs.String("snapshot", "", "telemetry snapshot file (file source)")
	maxAge := fs.Duration("max-age", 15*time.Second, "maximum telemetry sample age (file source)")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	if *interval <= 0 {
		fmt.Fprintln(stderr, "exporter: -interval must be > 0")
		return 2
	}
	if *maxAge < 0 {
		fmt.Fprintln(stderr, "exporter: -max-age must be >= 0")
		return 2
	}
	if *maxAge > 0 && maxAge.Milliseconds() == 0 {
		fmt.Fprintln(stderr, "exporter: -max-age must be 0 or at least 1ms")
		return 2
	}

	registry := metrics.New()
	var ready atomic.Bool
	var run func()
	switch *source {
	case "scenario":
		run = func() {
			exporter.New(registry).RunOnce(time.Now().UnixMilli())
			ready.Store(true)
		}
	case "file":
		if *snapshot == "" {
			fmt.Fprintln(stderr, "exporter: -snapshot is required for the file source")
			return 2
		}
		run = func() {
			now := time.Now().UnixMilli()
			cards, snap, err := telemetry.Load(*snapshot, now, maxAge.Milliseconds())
			if err != nil {
				ready.Store(false)
				registry.Add("telemetry_load_errors_total", nil, 1)
				log.Printf("telemetry: %v", err)
				return
			}
			telemetry.Publish(registry, cards, now)
			registry.Set("telemetry_snapshot_timestamp_seconds", nil, float64(snap.SampledAtMillis)/1000)
			ready.Store(true)
		}
	default:
		fmt.Fprintf(stderr, "exporter: unsupported source %q\n", *source)
		return 2
	}
	run()
	go func() {
		ticker := time.NewTicker(*interval)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if err := registry.WritePrometheus(w); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			http.Error(w, "exporter: no successful load yet", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("core exporter listening on %s (source %s)", *addr, *source)
	if err := server.ListenAndServe(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
