// Command extender runs the HTTP extender.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const maxBodyBytes = 1 << 20

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	margin := flag.Int64("margin-mib", 512, "reconciliation margin in MiB")
	maxAge := flag.Duration("max-age", 10*time.Second, "maximum telemetry sample age; zero disables the check")
	tlsCert := flag.String("tls-cert", "", "TLS certificate file; requires -tls-key")
	tlsKey := flag.String("tls-key", "", "TLS key file; requires -tls-cert")
	authToken := flag.String("auth-token", os.Getenv("EXTENDER_AUTH_TOKEN"), "shared bearer token; empty disables authentication")
	flag.Parse()

	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("both -tls-cert and -tls-key are required for TLS")
	}

	registry := metrics.New()
	handler := newHandler(reconcile.Gate{
		MarginMiB:    *margin,
		MaxAgeMillis: maxAge.Milliseconds(),
	}, registry)
	handler.token = *authToken
	mux := http.NewServeMux()
	mux.HandleFunc("/filter", handler.instrument("filter", handler.authorize(handler.filter)))
	mux.HandleFunc("/prioritize", handler.instrument("prioritize", handler.authorize(handler.prioritize)))
	mux.HandleFunc("/preempt", handler.instrument("preempt", handler.authorize(handler.preempt)))
	mux.HandleFunc("/metrics", handler.metrics)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if *tlsCert != "" {
		log.Printf("extender listening on %s (TLS)", *addr)
		if err := server.ListenAndServeTLS(*tlsCert, *tlsKey); err != nil {
			log.Fatal(err)
		}
		return
	}
	log.Printf("extender listening on %s", *addr)
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

type handler struct {
	gate     reconcile.Gate
	checker  feasibility.Checker
	scorer   scoring.Scorer
	registry *metrics.Registry
	token    string
}

func newHandler(gate reconcile.Gate, registry *metrics.Registry) *handler {
	return &handler{
		gate:     gate,
		checker:  feasibility.Checker{},
		scorer:   scoring.Scorer{Weights: scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5}},
		registry: registry,
	}
}

func (h *handler) filter(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req protocol.FilterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod := toPod(req.Pod)
	cards := make([]string, 0, len(req.Cards))
	firstReason := ""
	gate := h.gate
	gate.NowMillis = time.Now().UnixMilli()
	// Per-card gauges describe the cards in the most recent filter request.
	// Reset them so a card that leaves the request does not keep its last value.
	// Counters stay cumulative.
	h.registry.Delete("directory_stale_cards")
	h.registry.Delete("reconcile_gap_mib")
	for _, c := range req.Cards {
		card := toCard(c)
		stale := 0.0
		if card.Stale {
			stale = 1
		}
		h.registry.Set("directory_stale_cards", metrics.Labels{"node": card.Node, "card": card.ID}, stale)
		h.registry.Set("reconcile_gap_mib", metrics.Labels{"node": card.Node, "card": card.ID}, float64(card.GapMiB()))

		decision := gate.Check(pod, card)
		h.registry.Add("reconcile_decisions_total", metrics.Labels{
			"decision": decisionName(decision.Admit),
			"reason":   decision.Reason,
			"node":     card.Node,
			"card":     card.ID,
		}, 1)
		if !decision.Admit {
			if firstReason == "" {
				firstReason = decision.Reason
			}
			continue
		}
		fit := h.checker.Check(pod, card)
		if !fit.Admit {
			h.registry.Add("feasibility_rejections_total", metrics.Labels{
				"reason": fit.Reason,
				"node":   card.Node,
				"card":   card.ID,
			}, 1)
			if firstReason == "" {
				firstReason = fit.Reason
			}
			continue
		}
		cards = append(cards, card.ID)
	}
	resp := protocol.FilterResponse{Cards: cards}
	if len(cards) == 0 {
		resp.Reason = firstReason
	}
	writeJSON(w, resp)
}

func (h *handler) prioritize(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req protocol.PrioritizeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod := toPod(req.Pod)
	scores := make([]protocol.CardScore, 0, len(req.Cards))
	for _, c := range req.Cards {
		card := toCard(c)
		scores = append(scores, protocol.CardScore{CardID: card.ID, Score: h.scorer.Score(pod, card)})
	}
	sort.SliceStable(scores, func(i, j int) bool { return scores[i].Score > scores[j].Score })
	writeJSON(w, protocol.PrioritizeResponse{Scores: scores})
}

func (h *handler) preempt(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req protocol.PreemptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	victims := append([]protocol.Victim(nil), req.Victims...)
	if req.Pod.ID == "" && req.Card.ID == "" {
		// Legacy payload: keep the sort-only response. There is no card budget
		// to test, so the response reports feasible with no reason.
		sort.SliceStable(victims, func(i, j int) bool {
			if victims[i].Priority != victims[j].Priority {
				return victims[i].Priority < victims[j].Priority
			}
			return victims[i].RestartCost < victims[j].RestartCost
		})
		order := make([]string, 0, len(victims))
		for _, v := range victims {
			order = append(order, v.PodID)
		}
		writeJSON(w, protocol.PreemptResponse{Order: order, Feasible: true})
		return
	}

	candidates := make([]preempt.Victim, 0, len(req.Victims))
	for _, v := range req.Victims {
		candidates = append(candidates, preempt.Victim{
			LeaseID:     v.LeaseID,
			PodID:       v.PodID,
			CardID:      v.CardID,
			Priority:    v.Priority,
			RestartCost: v.RestartCost,
			MemoryMiB:   v.MemoryMiB,
			Slices:      v.Slices,
		})
	}
	plan := preempt.Plan(preempt.Request{Pod: toPod(req.Pod), Card: toCard(req.Card), Victims: candidates})
	writeJSON(w, protocol.PreemptResponse{Order: plan.Order, Feasible: plan.Feasible, Reason: plan.Reason})
}

func (h *handler) metrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	if err := h.registry.WritePrometheus(w); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *handler) authorize(next http.HandlerFunc) http.HandlerFunc {
	if h.token == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+h.token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (h *handler) instrument(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h.registry.Add("extender_requests_total", metrics.Labels{"method": method}, 1)
		next(sw, r)
		if sw.status >= http.StatusBadRequest {
			h.registry.Add("extender_errors_total", metrics.Labels{"method": method}, 1)
		}
		h.registry.Observe("extender_request_duration_seconds", metrics.Labels{"method": method}, time.Since(start).Seconds())
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func requirePost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost {
		return true
	}
	w.Header().Set("Allow", http.MethodPost)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

func decisionName(admit bool) string {
	if admit {
		return "admit"
	}
	return "reject"
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func toPod(p protocol.Pod) model.Pod {
	return model.Pod{
		ID: p.ID, Slices: p.Slices, MemoryMiB: p.MemoryMiB,
		DeadlineMillis: p.DeadlineMillis, Tenant: p.Tenant, Sensitive: p.Sensitive,
	}
}

func toCard(c protocol.Card) model.Card {
	return model.Card{
		ID: c.ID, Node: c.Node, Form: model.Form(c.Form),
		SliceCount: c.SliceCount, UsedSlices: c.UsedSlices, MemoryMiB: c.MemoryMiB,
		DeclaredFreeMiB: c.DeclaredFreeMiB, MeasuredFreeMiB: c.MeasuredFreeMiB,
		MeasuredUsedMiB: c.MeasuredUsedMiB, MeasuredAtMillis: c.MeasuredAtMillis, Stale: c.Stale,
	}
}
