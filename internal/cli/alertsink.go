package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

func runAlertSink(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("alert-sink", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", ":9099", "listen address")
	if err := fs.Parse(args); err != nil {
		return flagParseExit(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/alerts", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var payload []map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, alert := range payload {
			labels, _ := alert["labels"].(map[string]any)
			name, _ := labels["alertname"].(string)
			status, _ := alert["status"].(string)
			log.Printf("alert received: %s (%s)", name, status)
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("alert sink listening on %s", *addr)
	if err := server.ListenAndServe(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
