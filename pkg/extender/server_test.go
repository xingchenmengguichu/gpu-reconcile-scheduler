package extender

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newTestHandler() *Handler {
	return NewHandler(reconcile.Gate{MarginMiB: 512}, metrics.New())
}

func post(t *testing.T, h http.HandlerFunc, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(data))
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestFilter(t *testing.T) {
	h := newTestHandler()
	req := protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 3700},
		Cards: []protocol.Card{
			{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096},
			{ID: "card-1", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
	}
	rec := post(t, h.filter, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 1 || resp.Cards[0] != "card-1" {
		t.Fatalf("unexpected cards: %+v", resp.Cards)
	}
	if resp.Reason != "" {
		t.Fatalf("reason = %q, want empty when a card passes", resp.Reason)
	}
}

func TestFilterRejectsStale(t *testing.T) {
	h := newTestHandler()
	req := protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{
			{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, Stale: true},
		},
	}
	rec := post(t, h.filter, req)
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 0 || resp.Reason != reconcile.ReasonStale {
		t.Fatalf("unexpected response: %+v", resp)
	}
	var metricsText bytes.Buffer
	if err := h.registry.WritePrometheus(&metricsText); err != nil {
		t.Fatal(err)
	}
	want := `reconcile_decisions_total{card="card-0",decision="reject",node="node-0",reason="stale_telemetry"} 1`
	if !strings.Contains(metricsText.String(), want) {
		t.Fatalf("metrics are missing node/card labels:\n%s", metricsText.String())
	}
}

func TestFilterRejectsOldSample(t *testing.T) {
	h := NewHandler(reconcile.Gate{MarginMiB: 512, MaxAgeMillis: 10_000}, metrics.New())
	req := protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
			DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
			MeasuredAtMillis: time.Now().Add(-time.Hour).UnixMilli(),
		}},
	}
	rec := post(t, h.filter, req)
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 0 || resp.Reason != reconcile.ReasonStale {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestMetrics(t *testing.T) {
	h := newTestHandler()
	req := protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 3700},
		Cards: []protocol.Card{
			{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096},
		},
	}
	post(t, h.filter, req)

	rec := httptest.NewRecorder()
	h.metrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	out := rec.Body.String()
	want := []string{
		`reconcile_decisions_total{card="card-0",decision="reject",node="node-0",reason="measured_shortfall"} 1`,
		`reconcile_gap_mib{card="card-0",node="node-0"} 4096`,
		`directory_stale_cards{card="card-0",node="node-0"} 0`,
	}
	for _, line := range want {
		if !strings.Contains(out, line) {
			t.Fatalf("metrics output is missing %q:\n%s", line, out)
		}
	}
}

func TestMethodNotAllowed(t *testing.T) {
	h := newTestHandler()
	rec := httptest.NewRecorder()
	h.filter(rec, httptest.NewRequest(http.MethodGet, "/filter", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	if rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("Allow = %q", rec.Header().Get("Allow"))
	}
}

func TestGaugeReset(t *testing.T) {
	h := newTestHandler()
	first := protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{{ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096}},
	}
	post(t, h.filter, first)

	second := protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{{ID: "card-1", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 2048}},
	}
	post(t, h.filter, second)

	rec := httptest.NewRecorder()
	h.metrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	out := rec.Body.String()
	if strings.Contains(out, `reconcile_gap_mib{card="card-0"`) {
		t.Fatalf("stale card gauge was not reset:\n%s", out)
	}
	if strings.Contains(out, `directory_stale_cards{card="card-0"`) {
		t.Fatalf("stale card gauge was not reset:\n%s", out)
	}
	if !strings.Contains(out, `reconcile_gap_mib{card="card-1",node="node-0"} 6144`) {
		t.Fatalf("new card gauge is missing:\n%s", out)
	}
}

func TestAuthorize(t *testing.T) {
	h := newTestHandler()
	h.token = "secret"
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	protected := h.authorize(ok)

	rec := httptest.NewRecorder()
	protected(rec, httptest.NewRequest(http.MethodPost, "/filter", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", rec.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/filter", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	protected(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status with token = %d, want 200", rec.Code)
	}
}

func TestPrioritize(t *testing.T) {
	h := newTestHandler()
	req := protocol.PrioritizeRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024, Sensitive: true},
		Cards: []protocol.Card{
			{ID: "noisy", Node: "node-0", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096, MeasuredUsedMiB: 4096},
			{ID: "quiet", Node: "node-0", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		},
	}
	rec := post(t, h.prioritize, req)
	var resp protocol.PrioritizeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Scores) != 2 || resp.Scores[0].CardID != "quiet" {
		t.Fatalf("unexpected order: %+v", resp.Scores)
	}
}

func TestFilterReasonPrecedence(t *testing.T) {
	h := newTestHandler()
	pod := protocol.Pod{ID: "pod", Slices: 1, MemoryMiB: 3700}
	stale := protocol.Card{ID: "stale", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, Stale: true}
	short := protocol.Card{ID: "short", Node: "node-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 4096}
	for _, cards := range [][]protocol.Card{{stale, short}, {short, stale}} {
		rec := post(t, h.filter, protocol.FilterRequest{Pod: pod, Cards: cards})
		var resp protocol.FilterResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Reason != reconcile.ReasonStale {
			t.Fatalf("reason = %q, want %q for order %v", resp.Reason, reconcile.ReasonStale, cards)
		}
	}
}

func TestFilterRejectsInvalidInput(t *testing.T) {
	h := newTestHandler()
	cases := []protocol.FilterRequest{
		{
			Pod:   protocol.Pod{ID: "bad", Slices: -1, MemoryMiB: 1024},
			Cards: []protocol.Card{{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}},
		},
		{
			Pod:   protocol.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024},
			Cards: []protocol.Card{{ID: "card-0", SliceCount: 4, UsedSlices: 5, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}},
		},
		{
			Pod:   protocol.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024},
			Cards: []protocol.Card{{ID: "card-0", SliceCount: 4, MemoryMiB: -1, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192}},
		},
	}
	for i, req := range cases {
		if rec := post(t, h.filter, req); rec.Code != http.StatusBadRequest {
			t.Fatalf("case %d: status = %d, want 400: %s", i, rec.Code, rec.Body.String())
		}
	}
}

func TestPreemptRejectsInvalidInput(t *testing.T) {
	h := newTestHandler()
	req := protocol.PreemptRequest{
		Pod:  protocol.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024},
		Card: protocol.Card{ID: "card-0", SliceCount: 4, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192},
		Victims: []protocol.Victim{
			{LeaseID: "lease-1", PodID: "old", CardID: "card-0", MemoryMiB: -1},
		},
	}
	if rec := post(t, h.preempt, req); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestPreempt(t *testing.T) {
	h := newTestHandler()
	req := protocol.PreemptRequest{Victims: []protocol.Victim{
		{PodID: "low", Priority: 1, RestartCost: 2},
		{PodID: "high", Priority: 5, RestartCost: 1},
		{PodID: "cheap", Priority: 1, RestartCost: 1},
	}}
	rec := post(t, h.preempt, req)
	var resp protocol.PreemptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	want := []string{"cheap", "low", "high"}
	for i := range want {
		if resp.Order[i] != want[i] {
			t.Fatalf("order = %v, want %v", resp.Order, want)
		}
	}
	if !resp.Feasible {
		t.Fatal("legacy victim ordering should report feasible")
	}
}

func TestPreemptLegacyEmptyIsNotFeasible(t *testing.T) {
	h := newTestHandler()
	rec := post(t, h.preempt, protocol.PreemptRequest{})
	var resp protocol.PreemptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Feasible || resp.Reason != "no_victims" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestPreemptPlan(t *testing.T) {
	h := newTestHandler()
	req := protocol.PreemptRequest{Pod: protocol.Pod{ID: "new", Slices: 2, MemoryMiB: 4096},
		Card: protocol.Card{ID: "card-0", Node: "node-0", SliceCount: 4, UsedSlices: 3, MemoryMiB: 8192, MeasuredFreeMiB: 1024},
		Victims: []protocol.Victim{
			{LeaseID: "lease-2", PodID: "old", CardID: "card-0", Priority: 1, RestartCost: 1, MemoryMiB: 4096, Slices: 2},
		},
	}
	rec := post(t, h.preempt, req)
	var resp protocol.PreemptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Feasible || len(resp.Order) != 1 || resp.Order[0] != "lease-2" {
		t.Fatalf("unexpected plan: %+v", resp)
	}
}

func TestFilterStaleGaugeUsesGateAge(t *testing.T) {
	h := NewHandler(reconcile.Gate{MarginMiB: 0, MaxAgeMillis: 1000}, metrics.New())
	req := protocol.FilterRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{{
			ID: "card-0", Node: "node-0", SliceCount: 4, MemoryMiB: 8192,
			DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192,
			MeasuredAtMillis: time.Now().Add(-2 * time.Second).UnixMilli(),
		}},
	}
	post(t, h.filter, req)
	rec := httptest.NewRecorder()
	h.metrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	out := rec.Body.String()
	want := `directory_stale_cards{card="card-0",node="node-0"} 1`
	if !strings.Contains(out, want) {
		t.Fatalf("stale gauge did not include max-age:\n%s", out)
	}
}
