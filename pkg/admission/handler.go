// Package admission serves the single-writer, journal-backed admission API.
//
// It validates a pod request against a supplied card snapshot, applies the
// measured gate and feasibility checks, and persists active leases through
// lease.Store. The service is single-writer: it does not provide leader
// election, multi-host fencing, or device enforcement.
package admission

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

const maxBodyBytes = 1 << 20

// Config configures an admission Handler.
type Config struct {
	Store   *lease.Store
	Gate    reconcile.Gate
	Checker feasibility.Checker
	// Cards is the authoritative card source for admission decisions. It is
	// required unless AllowRequestCards is explicitly enabled for trusted
	// development callers.
	Cards CardSource
	// AllowRequestCards accepts cards from the request body. This is an explicit
	// insecure development mode: callers can forge capacity and measurements.
	AllowRequestCards bool
	// Token enables bearer authentication on the admission and status routes
	// when non-empty. Health, readiness, and metrics probes stay unauthenticated.
	Token string
	// Registry receives admission metrics; nil creates a private registry.
	Registry *metrics.Registry
	// Ready returns a non-nil error when /readyz should return 503.
	Ready func() error
	// Now overrides the clock for tests; nil uses time.Now.
	Now func() int64
}

// Handler serves the admission HTTP API.
type Handler struct {
	store             *lease.Store
	gate              reconcile.Gate
	checker           feasibility.Checker
	cards             CardSource
	allowRequestCards bool
	token             string
	registry          *metrics.Registry
	ready             func() error
	now               func() int64
}

// AdmitRequest is the /admit request body. With a configured CardSource the
// caller supplies pod, card_id, and node; the legacy card field is rejected.
// The card field is only accepted when AllowRequestCards is explicitly set.
type AdmitRequest struct {
	Pod    protocol.Pod  `json:"pod"`
	CardID string        `json:"card_id,omitempty"`
	Node   string        `json:"node,omitempty"`
	Card   protocol.Card `json:"card,omitempty"`
}

// LeaseIDRequest is the /complete and /abort request body.
type LeaseIDRequest struct {
	LeaseID string `json:"lease_id"`
}

// LeaseView is the wire representation of a lease.
type LeaseView struct {
	ID               string `json:"id"`
	PodID            string `json:"pod_id"`
	CardID           string `json:"card_id"`
	Node             string `json:"node"`
	State            string `json:"state"`
	StartMillis      int64  `json:"start_millis"`
	EndMillis        int64  `json:"end_millis"`
	LastActiveMillis int64  `json:"last_active_millis"`
	MemoryMiB        int64  `json:"memory_mib"`
	Slices           int    `json:"slices"`
	Tenant           string `json:"tenant"`
	Sensitive        bool   `json:"sensitive"`
}

// LeaseResponse wraps one lease in a response.
type LeaseResponse struct {
	Lease LeaseView `json:"lease"`
}

// StatusResponse reports the journal position and lease counts.
type StatusResponse struct {
	Epoch    uint64      `json:"epoch"`
	Revision uint64      `json:"revision"`
	Live     int         `json:"live"`
	Terminal int         `json:"terminal"`
	Leases   []LeaseView `json:"leases"`
}

// ErrorResponse is a JSON error body.
type ErrorResponse struct {
	Error string `json:"error"`
}

// NewHandler creates an admission handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("admission: store is required")
	}
	if cfg.Cards == nil && !cfg.AllowRequestCards {
		return nil, fmt.Errorf("admission: a card source is required unless request cards are explicitly allowed")
	}
	if cfg.Now == nil {
		cfg.Now = func() int64 { return time.Now().UnixMilli() }
	}
	registry := cfg.Registry
	if registry == nil {
		registry = metrics.New()
	}
	return &Handler{
		store:             cfg.Store,
		gate:              cfg.Gate,
		checker:           cfg.Checker,
		cards:             cfg.Cards,
		allowRequestCards: cfg.AllowRequestCards,
		token:             cfg.Token,
		registry:          registry,
		ready:             cfg.Ready,
		now:               cfg.Now,
	}, nil
}

// Mux returns the admission routes.
func (h *Handler) Mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/admit", h.instrument("admit", h.authorize(h.admit)))
	mux.HandleFunc("/reserve", h.instrument("reserve", h.authorize(h.reserve)))
	mux.HandleFunc("/complete", h.instrument("complete", h.authorize(h.complete)))
	mux.HandleFunc("/abort", h.instrument("abort", h.authorize(h.abort)))
	mux.HandleFunc("/activate", h.instrument("activate", h.authorize(h.activate)))
	mux.HandleFunc("/unreserve", h.instrument("unreserve", h.authorize(h.unreserve)))
	mux.HandleFunc("/heartbeat", h.instrument("heartbeat", h.authorize(h.heartbeat)))
	mux.HandleFunc("/status", h.instrument("status", h.authorize(h.status)))
	mux.HandleFunc("/metrics", h.metrics)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", h.readyz)
	return mux
}

func (h *Handler) readyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.ready != nil {
		if err := h.ready(); err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (h *Handler) instrument(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h.registry.Add("admission_requests_total", metrics.Labels{"method": method}, 1)
		rec := &statusWriter{ResponseWriter: w}
		next(rec, r)
		h.registry.Observe("admission_request_duration_seconds", metrics.Labels{"method": method}, time.Since(start).Seconds())
		if rec.status >= 400 {
			h.registry.Add("admission_errors_total", metrics.Labels{
				"method": method,
				"code":   statusCodeName(rec.status),
			}, 1)
		}
	}
}

func statusCodeName(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusConflict:
		return "conflict"
	case http.StatusServiceUnavailable:
		return "unavailable"
	case http.StatusInternalServerError:
		return "internal"
	default:
		return "other"
	}
}

func (h *Handler) metrics(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if err := h.updateGauges(); err != nil {
		writeLeaseError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	if err := h.registry.WritePrometheus(w); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (h *Handler) updateGauges() error {
	snap, err := h.store.Snapshot()
	if err != nil {
		return err
	}
	counts := map[model.LeaseState]int{
		model.LeasePending: 0, model.LeaseActive: 0, model.LeaseReleased: 0,
		model.LeaseExpired: 0, model.LeaseFailed: 0,
	}
	for _, l := range snap.Leases {
		counts[l.State]++
	}
	states := []model.LeaseState{
		model.LeasePending, model.LeaseActive, model.LeaseReleased,
		model.LeaseExpired, model.LeaseFailed,
	}
	series := make([]metrics.Series, 0, len(states))
	for _, state := range states {
		series = append(series, metrics.Series{
			Labels: metrics.Labels{"state": string(state)},
			Value:  float64(counts[state]),
		})
	}
	h.registry.ReplaceGauge("admission_leases", series)
	h.registry.Set("admission_journal_epoch", nil, float64(snap.Epoch))
	h.registry.Set("admission_journal_revision", nil, float64(snap.Revision))
	ready := 1.0
	if h.ready != nil {
		if err := h.ready(); err != nil {
			ready = 0
		}
	}
	h.registry.Set("admission_ready", nil, ready)
	return nil
}

func (h *Handler) authorize(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.token != "" {
			const prefix = "Bearer "
			auth := r.Header.Get("Authorization")
			if len(auth) != len(prefix)+len(h.token) || auth[:len(prefix)] != prefix ||
				subtle.ConstantTimeCompare([]byte(auth[len(prefix):]), []byte(h.token)) != 1 {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		next(w, r)
	}
}

func (h *Handler) admit(w http.ResponseWriter, r *http.Request) {
	h.admitRequest(w, r, false)
}

func (h *Handler) reserve(w http.ResponseWriter, r *http.Request) {
	h.admitRequest(w, r, true)
}

func (h *Handler) admitRequest(w http.ResponseWriter, r *http.Request, reserve bool) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req AdmitRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validatePod(req.Pod); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := h.now()
	if now < 0 {
		writeError(w, http.StatusInternalServerError, "admission: clock returned a negative timestamp")
		return
	}
	pod := toPod(req.Pod)
	var card model.Card
	switch {
	case req.Card != (protocol.Card{}):
		if !h.allowRequestCards {
			writeError(w, http.StatusBadRequest, "request-supplied cards are disabled; use card_id and node")
			return
		}
		if err := validateCard(req.Card); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		card = toCard(req.Card)
	case h.cards == nil:
		writeError(w, http.StatusBadRequest, "card_id and node are required")
		return
	default:
		if req.CardID == "" || req.Node == "" {
			writeError(w, http.StatusBadRequest, "card_id and node are required")
			return
		}
		cardList, err := h.cards.Cards(now)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		resolved, ok := findCard(cardList, req.Node, req.CardID)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("card %q was not found on node %q", req.CardID, req.Node))
			return
		}
		card = resolved
	}
	placement := model.Placement{Node: card.Node, CardID: card.ID}
	check := func(leases []model.Lease) error {
		effective := effectiveCard(card, leases)
		gate := h.gate
		gate.NowMillis = now
		if decision := gate.Check(pod, effective); !decision.Admit {
			return &requestError{status: http.StatusConflict, message: "gate: " + decision.Reason}
		}
		if fit := h.checker.Check(pod, effective); !fit.Admit {
			return &requestError{status: http.StatusConflict, message: "feasibility: " + fit.Reason}
		}
		return nil
	}
	var created model.Lease
	var err error
	if reserve {
		created, err = h.store.ReserveWithCheck(pod, placement, card, now, check)
	} else {
		created, err = h.store.AdmitWithCheck(pod, placement, card, now, check)
	}
	if err != nil {
		writeLeaseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, LeaseResponse{Lease: toLeaseView(created)})
}

func (h *Handler) complete(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, h.store.Complete)
}

func (h *Handler) abort(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, h.store.Abort)
}

func (h *Handler) activate(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, h.store.Activate)
}

func (h *Handler) unreserve(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, h.store.Unreserve)
}

func (h *Handler) heartbeat(w http.ResponseWriter, r *http.Request) {
	h.transition(w, r, h.store.MarkActive)
}

func (h *Handler) transition(w http.ResponseWriter, r *http.Request, apply func(string, int64) (model.Lease, error)) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req LeaseIDRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.LeaseID == "" {
		writeError(w, http.StatusBadRequest, "lease_id is required")
		return
	}
	now := h.now()
	if now < 0 {
		writeError(w, http.StatusInternalServerError, "admission: clock returned a negative timestamp")
		return
	}
	updated, err := apply(req.LeaseID, now)
	if err != nil {
		writeLeaseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, LeaseResponse{Lease: toLeaseView(updated)})
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	snap, err := h.store.Snapshot()
	if err != nil {
		writeLeaseError(w, err)
		return
	}
	resp := StatusResponse{
		Epoch:    snap.Epoch,
		Revision: snap.Revision,
	}
	views := make([]LeaseView, 0, len(snap.Leases))
	for _, l := range snap.Leases {
		views = append(views, toLeaseView(l))
		if l.State == model.LeaseActive || l.State == model.LeasePending {
			resp.Live++
		} else {
			resp.Terminal++
		}
	}
	resp.Leases = views
	writeJSON(w, http.StatusOK, resp)
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) error {
	if r.Body == nil {
		return fmt.Errorf("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("request body must contain one JSON object")
		}
		return err
	}
	return nil
}

type requestError struct {
	status  int
	message string
}

func (e *requestError) Error() string { return e.message }

func writeLeaseError(w http.ResponseWriter, err error) {
	var reqErr *requestError
	if errors.As(err, &reqErr) {
		writeError(w, reqErr.status, reqErr.message)
		return
	}
	switch {
	case errors.Is(err, lease.ErrLeaseNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, lease.ErrInvalidTransition), errors.Is(err, lease.ErrConflict), errors.Is(err, lease.ErrCapacity),
		errors.Is(err, lease.ErrClockRegression):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, lease.ErrFenced), errors.Is(err, lease.ErrStaleRevision):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, ErrorResponse{Error: message})
}

func validatePod(p protocol.Pod) error {
	if p.ID == "" {
		return fmt.Errorf("pod has no id")
	}
	if p.Slices < 0 {
		return fmt.Errorf("pod %q has a negative slice count", p.ID)
	}
	if p.MemoryMiB < 0 {
		return fmt.Errorf("pod %q has a negative memory request", p.ID)
	}
	if p.DeadlineMillis < 0 {
		return fmt.Errorf("pod %q has a negative deadline", p.ID)
	}
	if p.Priority < 0 {
		return fmt.Errorf("pod %q has a negative priority", p.ID)
	}
	return nil
}

func validateCard(c protocol.Card) error {
	if c.ID == "" {
		return fmt.Errorf("card has no id")
	}
	if c.Node == "" {
		return fmt.Errorf("card %q has no node", c.ID)
	}
	switch model.Form(c.Form) {
	case "", model.FormTimeSlice, model.FormVGPU, model.FormWhole:
	default:
		return fmt.Errorf("card %q has unknown form %q", c.ID, c.Form)
	}
	if c.SliceCount < 0 || c.UsedSlices < 0 || c.UsedSlices > c.SliceCount {
		return fmt.Errorf("card %q has an invalid slice count", c.ID)
	}
	if c.MemoryMiB < 0 || c.DeclaredFreeMiB < 0 || c.MeasuredFreeMiB < 0 || c.MeasuredUsedMiB < 0 || c.MeasuredAtMillis < 0 {
		return fmt.Errorf("card %q has a negative memory or timestamp value", c.ID)
	}
	if c.DeclaredFreeMiB > c.MemoryMiB || c.MeasuredFreeMiB > c.MemoryMiB || c.MeasuredUsedMiB > c.MemoryMiB || c.MeasuredFreeMiB+c.MeasuredUsedMiB > c.MemoryMiB {
		return fmt.Errorf("card %q has an inconsistent memory view", c.ID)
	}
	if c.SensitiveUsedMiB < 0 || c.SensitiveUsedMiB > c.MeasuredUsedMiB || c.SensitiveUsedMiB > c.MemoryMiB {
		return fmt.Errorf("card %q has an invalid sensitive used value", c.ID)
	}
	return nil
}

func toPod(p protocol.Pod) model.Pod {
	return model.Pod{
		ID: p.ID, Slices: p.Slices, MemoryMiB: p.MemoryMiB,
		DeadlineMillis: p.DeadlineMillis, Priority: p.Priority,
		Tenant: p.Tenant, Sensitive: p.Sensitive,
	}
}

func toCard(c protocol.Card) model.Card {
	return model.Card{
		ID: c.ID, Node: c.Node, Form: model.Form(c.Form),
		SliceCount: c.SliceCount, UsedSlices: c.UsedSlices, MemoryMiB: c.MemoryMiB,
		DeclaredFreeMiB: c.DeclaredFreeMiB, MeasuredFreeMiB: c.MeasuredFreeMiB,
		MeasuredUsedMiB: c.MeasuredUsedMiB, SensitiveUsedMiB: c.SensitiveUsedMiB,
		MeasuredAtMillis: c.MeasuredAtMillis, Stale: c.Stale,
	}
}

func toLeaseView(l model.Lease) LeaseView {
	return LeaseView{
		ID: l.ID, PodID: l.PodID, CardID: l.Placement.CardID, Node: l.Placement.Node,
		State: string(l.State), StartMillis: l.StartMillis, EndMillis: l.EndMillis,
		LastActiveMillis: l.LastActiveMillis, MemoryMiB: l.MemoryMiB, Slices: l.Slices,
		Tenant: l.Tenant, Sensitive: l.Sensitive,
	}
}
