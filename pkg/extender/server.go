// Package extender implements the HTTP decision service: filter, prioritize,
// and preempt over a card-based protocol. It never binds; the scheduler owns
// the bind.
package extender

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/preempt"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/runtimeconfig"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const maxBodyBytes = 1 << 20

// Options configures Run.
type Options struct {
	Addr       string
	MarginMiB  int64
	MaxAge     time.Duration
	TLSCert    string
	TLSKey     string
	AuthToken  string
	AdminAddr  string
	AdminToken string
	Registry   *metrics.Registry
}

// Run starts the HTTP server and blocks until it fails.
func Run(opts Options) error {
	if opts.Addr == "" {
		opts.Addr = ":8080"
	}
	if opts.Registry == nil {
		opts.Registry = metrics.New()
	}
	handler := NewHandler(reconcile.Gate{
		MarginMiB:    opts.MarginMiB,
		MaxAgeMillis: opts.MaxAge.Milliseconds(),
	}, opts.Registry)
	handler.token = opts.AuthToken

	if (opts.AdminAddr == "") != (opts.AdminToken == "") {
		return fmt.Errorf("extender: -admin-addr and -admin-token are required together")
	}
	if opts.AdminAddr != "" {
		admin := &http.Server{
			Addr:              opts.AdminAddr,
			Handler:           handler.AdminMux(opts.AdminToken),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      10 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		go func() {
			log.Printf("extender admin listening on %s", opts.AdminAddr)
			if err := admin.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("extender admin: %v", err)
			}
		}()
	}

	server := &http.Server{
		Addr:              opts.Addr,
		Handler:           handler.Mux(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if opts.TLSCert != "" {
		log.Printf("extender listening on %s (TLS)", opts.Addr)
		return server.ListenAndServeTLS(opts.TLSCert, opts.TLSKey)
	}
	log.Printf("extender listening on %s", opts.Addr)
	return server.ListenAndServe()
}

// Handler is the HTTP decision service.
type Handler struct {
	gate     reconcile.Gate
	checker  feasibility.Checker
	scorer   scoring.Scorer
	registry *metrics.Registry
	store    *runtimeconfig.Store
	token    string
}

// NewHandler creates a handler with the default feasibility checker and score
// weights. The runtime store starts from the supplied gate.
func NewHandler(gate reconcile.Gate, registry *metrics.Registry) *Handler {
	if registry == nil {
		registry = metrics.New()
	}
	store := runtimeconfig.New(runtimeconfig.State{
		ReconcileEnabled: !gate.Disabled,
		MarginMiB:        gate.MarginMiB,
		MaxAgeMillis:     gate.MaxAgeMillis,
		Weights:          scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5},
	})
	return NewHandlerWithStore(gate, registry, store)
}

// NewHandlerWithStore creates a handler over an existing runtime store.
func NewHandlerWithStore(gate reconcile.Gate, registry *metrics.Registry, store *runtimeconfig.Store) *Handler {
	if registry == nil {
		registry = metrics.New()
	}
	if store == nil {
		store = runtimeconfig.New(runtimeconfig.State{
			ReconcileEnabled: !gate.Disabled,
			MarginMiB:        gate.MarginMiB,
			MaxAgeMillis:     gate.MaxAgeMillis,
			Weights:          scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5},
		})
	}
	handler := &Handler{
		gate:     gate,
		checker:  feasibility.Checker{},
		scorer:   scoring.Scorer{Weights: scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5}},
		registry: registry,
		store:    store,
	}
	handler.publishConfigMetrics(store.Snapshot())
	return handler
}

// Mux returns the HTTP routes. The metrics and probe endpoints stay outside
// the optional bearer token so a scrape does not need API credentials.
func (h *Handler) Mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/filter", h.instrument("filter", h.authorize(h.filter)))
	mux.HandleFunc("/prioritize", h.instrument("prioritize", h.authorize(h.prioritize)))
	mux.HandleFunc("/preempt", h.instrument("preempt", h.authorize(h.preempt)))
	mux.HandleFunc("/metrics", h.metrics)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

func (h *Handler) filter(w http.ResponseWriter, r *http.Request) {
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
	state := h.store.Snapshot()
	gate := h.gate
	gate.MarginMiB = state.MarginMiB
	gate.MaxAgeMillis = state.MaxAgeMillis
	gate.Disabled = !state.ReconcileEnabled
	gate.NowMillis = time.Now().UnixMilli()
	h.registry.Set("config_revision", nil, float64(state.Revision))
	reconcileEnabled := 0.0
	if state.ReconcileEnabled {
		reconcileEnabled = 1
	}
	h.registry.Set("feature_enabled", metrics.Labels{"feature": "reconcile"}, reconcileEnabled)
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

func (h *Handler) prioritize(w http.ResponseWriter, r *http.Request) {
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
	state := h.store.Snapshot()
	scorer := scoring.Scorer{Weights: state.Weights}
	scores := make([]protocol.CardScore, 0, len(req.Cards))
	for _, c := range req.Cards {
		card := toCard(c)
		scores = append(scores, protocol.CardScore{CardID: card.ID, Score: scorer.Score(pod, card)})
	}
	sort.SliceStable(scores, func(i, j int) bool { return scores[i].Score > scores[j].Score })
	writeJSON(w, protocol.PrioritizeResponse{Scores: scores})
}

func (h *Handler) preempt(w http.ResponseWriter, r *http.Request) {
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

func (h *Handler) metrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	if err := h.registry.WritePrometheus(w); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *Handler) authorize(next http.HandlerFunc) http.HandlerFunc {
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

func (h *Handler) instrument(method string, next http.HandlerFunc) http.HandlerFunc {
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
