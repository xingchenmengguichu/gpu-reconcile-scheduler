// Command extender runs the HTTP extender.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"sort"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	margin := flag.Int64("margin-mib", 512, "reconciliation margin in MiB")
	flag.Parse()

	handler := newHandler(reconcile.Gate{MarginMiB: *margin})
	mux := http.NewServeMux()
	mux.HandleFunc("/filter", handler.filter)
	mux.HandleFunc("/prioritize", handler.prioritize)
	mux.HandleFunc("/preempt", handler.preempt)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	server := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("extender listening on %s", *addr)
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

type handler struct {
	gate    reconcile.Gate
	checker feasibility.Checker
	scorer  scoring.Scorer
}

func newHandler(gate reconcile.Gate) *handler {
	return &handler{
		gate:    gate,
		checker: feasibility.Checker{},
		scorer:  scoring.Scorer{Weights: scoring.Weights{Interference: 1, Accounting: 1, Fragmentation: 0.5}},
	}
}

func (h *handler) filter(w http.ResponseWriter, r *http.Request) {
	var req protocol.FilterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pod := toPod(req.Pod)
	var out []string
	for _, c := range req.Cards {
		card := toCard(c)
		if !h.checker.Fits(pod, card) {
			continue
		}
		if !h.gate.Check(pod, card).Admit {
			continue
		}
		out = append(out, card.ID)
	}
	writeJSON(w, protocol.FilterResponse{Cards: out})
}

func (h *handler) prioritize(w http.ResponseWriter, r *http.Request) {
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
	var req protocol.PreemptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	victims := append([]protocol.Victim(nil), req.Victims...)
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
	writeJSON(w, protocol.PreemptResponse{Order: order})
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
		MeasuredUsedMiB: c.MeasuredUsedMiB, Stale: c.Stale,
	}
}
