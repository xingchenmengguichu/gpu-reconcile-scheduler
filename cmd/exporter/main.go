// Command exporter serves the reference core metrics: binds, completions,
// leases, and fairness. It runs a deterministic scenario; it is not a
// production controller.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/exporter"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
)

func main() {
	addr := flag.String("addr", ":9090", "listen address")
	interval := flag.Duration("interval", 5*time.Second, "scenario interval")
	flag.Parse()

	registry := metrics.New()
	run := func() { exporter.New(registry).RunOnce(time.Now().UnixMilli()) }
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
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("core exporter listening on %s", *addr)
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
