package cli

import (
	"bytes"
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
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		payload, err := decodeAlertPayload(body)
		if err != nil {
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

// decodeAlertPayload accepts both the legacy JSON array of alert objects and
// the Alertmanager v0.27 webhook envelope ({"status":"...","alerts":[...]}).
func decodeAlertPayload(body []byte) ([]map[string]any, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	if trimmed[0] == '[' {
		var alerts []map[string]any
		if err := json.Unmarshal(trimmed, &alerts); err != nil {
			return nil, err
		}
		return alerts, nil
	}
	var envelope struct {
		Status string           `json:"status"`
		Alerts []map[string]any `json:"alerts"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, err
	}
	for _, alert := range envelope.Alerts {
		if _, ok := alert["status"]; !ok && envelope.Status != "" {
			alert["status"] = envelope.Status
		}
	}
	return envelope.Alerts, nil
}
