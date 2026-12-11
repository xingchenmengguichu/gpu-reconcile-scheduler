package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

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
	h := newHandler(reconcile.Gate{MarginMiB: 512})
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
}

func TestPrioritize(t *testing.T) {
	h := newHandler(reconcile.Gate{MarginMiB: 512})
	req := protocol.PrioritizeRequest{
		Pod: protocol.Pod{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{
			{ID: "noisy", Node: "node-0", SliceCount: 8, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 8192, MeasuredUsedMiB: 4096},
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

func TestPreempt(t *testing.T) {
	h := newHandler(reconcile.Gate{MarginMiB: 512})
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
}
