package extender

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
)

func newFormPolicyHandler(t *testing.T, policy feasibility.FormPolicy) *Handler {
	t.Helper()
	h := NewHandler(reconcile.Gate{Disabled: true}, metrics.New())
	if err := h.ConfigureFormPolicy(policy); err != nil {
		t.Fatalf("ConfigureFormPolicy: %v", err)
	}
	return h
}

func formPolicyProtocolCard(id, form string, slices, used int, memory int64) protocol.Card {
	return protocol.Card{
		ID: id, Node: "node-" + id, Form: form, SliceCount: slices, UsedSlices: used,
		MemoryMiB: memory, DeclaredFreeMiB: memory, MeasuredFreeMiB: memory,
		MeasuredAtMillis: 1000,
	}
}

func TestExtenderConfigureFormPolicyValidation(t *testing.T) {
	h := NewHandler(reconcile.Gate{}, metrics.New())
	if err := h.ConfigureFormPolicy(feasibility.FormPolicy("bogus")); err == nil {
		t.Fatal("invalid form policy accepted")
	}
	for _, policy := range []feasibility.FormPolicy{"", feasibility.FormPolicyLegacy, feasibility.FormPolicyStrict} {
		if err := h.ConfigureFormPolicy(policy); err != nil {
			t.Fatalf("policy %q rejected: %v", policy, err)
		}
	}
}

func TestExtenderCardAPIFilterStrictFormPolicy(t *testing.T) {
	whole := formPolicyProtocolCard("whole", "whole", 4, 0, 8192)
	second := formPolicyProtocolCard("second", "whole", 4, 1, 8192)
	timeslice := formPolicyProtocolCard("ts", "timeslice", 4, 0, 8192)
	empty := formPolicyProtocolCard("empty", "", 4, 0, 8192)
	h := newFormPolicyHandler(t, feasibility.FormPolicyStrict)

	rec := post(t, h.filter, protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "partial", Slices: 3, MemoryMiB: 8192},
		Cards: []protocol.Card{whole, second},
	})
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 0 || resp.Reason != feasibility.ReasonFormPolicy {
		t.Fatalf("partial whole filter = %+v, want form_policy", resp)
	}

	rec = post(t, h.filter, protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{whole, timeslice, empty},
	})
	resp = protocol.FilterResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 1 || resp.Cards[0] != "ts" || resp.Reason != "" {
		t.Fatalf("mixed filter = %+v, want only ts", resp)
	}

	rec = post(t, h.filter, protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "full", Slices: 4, MemoryMiB: 8192},
		Cards: []protocol.Card{whole, second},
	})
	resp = protocol.FilterResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 1 || resp.Cards[0] != "whole" || resp.Reason != "" {
		t.Fatalf("full-card filter = %+v, want whole only", resp)
	}

	legacy := NewHandler(reconcile.Gate{Disabled: true}, metrics.New())
	rec = post(t, legacy.filter, protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "partial", Slices: 3, MemoryMiB: 8192},
		Cards: []protocol.Card{whole},
	})
	resp = protocol.FilterResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 1 || resp.Cards[0] != "whole" {
		t.Fatalf("legacy partial whole filter = %+v, want whole", resp)
	}
}

func TestExtenderCardAPIPrioritizeStrictFormPolicy(t *testing.T) {
	whole := formPolicyProtocolCard("whole", "whole", 4, 0, 8192)
	timeslice := formPolicyProtocolCard("ts", "timeslice", 4, 0, 8192)
	h := newFormPolicyHandler(t, feasibility.FormPolicyStrict)
	rec := post(t, h.prioritize, protocol.PrioritizeRequest{
		Pod:   protocol.Pod{ID: "partial", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{whole, timeslice},
	})
	var resp protocol.PrioritizeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Scores) != 1 || resp.Scores[0].CardID != "ts" || resp.Scores[0].Score <= 0 {
		t.Fatalf("strict prioritize = %+v, want only ts with positive score", resp.Scores)
	}
}

func TestExtenderCardAPIPreemptStrictFormPolicy(t *testing.T) {
	h := newFormPolicyHandler(t, feasibility.FormPolicyStrict)
	card := formPolicyProtocolCard("whole", "whole", 4, 4, 8192)
	card.DeclaredFreeMiB = 0
	card.MeasuredFreeMiB = 0
	card.MeasuredUsedMiB = 8192
	victim := protocol.Victim{
		LeaseID: "lease-1", PodID: "old", CardID: card.ID,
		Priority: 1, MemoryMiB: 8192, Slices: 4,
	}
	full := protocol.Pod{ID: "new", Slices: 4, MemoryMiB: 8192}
	req := protocol.PreemptRequest{Pod: full, Card: card, Victims: []protocol.Victim{victim}}
	rec := post(t, h.preempt, req)
	var resp protocol.PreemptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Feasible || len(resp.Order) != 1 || resp.Order[0] != "lease-1" {
		t.Fatalf("strict full-card preempt = %+v, want victim order", resp)
	}

	partial := protocol.Pod{ID: "new", Slices: 3, MemoryMiB: 8192}
	req = protocol.PreemptRequest{Pod: partial, Card: card, Victims: []protocol.Victim{victim}}
	rec = post(t, h.preempt, req)
	resp = protocol.PreemptResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Feasible || resp.Reason != feasibility.ReasonFormPolicy {
		t.Fatalf("strict partial preempt = %+v, want form_policy rejection", resp)
	}
}

func formStandardCard(id, node, form string, usedSlices int, memory, free, used int64) map[string]any {
	return map[string]any{
		"id": id, "node": node, "form": form, "slice_count": 4, "used_slices": usedSlices,
		"memory_mib": memory, "free_mib": free, "used_mib": used,
		"declared_free_mib": memory, "sampled_at_millis": standardStamp,
	}
}

func TestExtenderStandardPathStrictFormPolicy(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		formStandardCard("card-whole", "node-whole", "whole", 0, 8192, 8192, 0),
		formStandardCard("card-used", "node-used", "whole", 1, 8192, 8192, 0),
		formStandardCard("card-ts", "node-ts", "timeslice", 0, 8192, 8192, 0),
	})
	h := standardHandler(t, path)
	if err := h.ConfigureFormPolicy(feasibility.FormPolicyStrict); err != nil {
		t.Fatal(err)
	}
	mux := h.Mux()
	rec := postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       gpuPod("partial", 3, 8192),
		"NodeNames": []string{"node-whole", "node-used", "node-ts"},
	})
	var result ExtenderFilterResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.NodeNames == nil || len(*result.NodeNames) != 1 || (*result.NodeNames)[0] != "node-ts" {
		t.Fatalf("strict standard filter node names = %v", result.NodeNames)
	}
	if result.FailedNodes["node-whole"] != feasibility.ReasonFormPolicy ||
		result.FailedNodes["node-used"] != feasibility.ReasonFormPolicy {
		t.Fatalf("strict standard filter failures = %+v", result.FailedNodes)
	}

	rec = postPath(t, mux, "/extender/filter", map[string]any{
		"Pod":       gpuPod("full", 4, 8192),
		"NodeNames": []string{"node-whole", "node-used", "node-ts"},
	})
	result = ExtenderFilterResult{}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.NodeNames == nil || len(*result.NodeNames) != 2 {
		t.Fatalf("full-card standard filter node names = %v", result.NodeNames)
	}
	if result.FailedNodes["node-used"] != feasibility.ReasonFormPolicy {
		t.Fatalf("full-card standard failures = %+v", result.FailedNodes)
	}

	rec = postPath(t, mux, "/extender/prioritize", map[string]any{
		"Pod":       gpuPod("partial", 1, 1024),
		"NodeNames": []string{"node-whole", "node-used", "node-ts"},
	})
	var scores HostPriorityList
	if err := json.Unmarshal(rec.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 1 || scores[0].Host != "node-ts" || scores[0].Score <= 0 {
		t.Fatalf("strict standard prioritize = %+v, want only node-ts", scores)
	}

	// Legacy standard handler keeps accepting the partial whole-card nodes.
	legacy := standardHandler(t, path).Mux()
	rec = postPath(t, legacy, "/extender/filter", map[string]any{
		"Pod":       gpuPod("partial", 1, 1024),
		"NodeNames": []string{"node-whole", "node-used"},
	})
	result = ExtenderFilterResult{}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.NodeNames == nil || len(*result.NodeNames) != 2 {
		t.Fatalf("legacy standard filter = %+v, want both nodes", result)
	}
}

func TestExtenderStrictFilterResponseRejectsEmptyForm(t *testing.T) {
	h := newFormPolicyHandler(t, feasibility.FormPolicyStrict)
	rec := post(t, h.filter, protocol.FilterRequest{
		Pod:   protocol.Pod{ID: "pod", Slices: 4, MemoryMiB: 8192},
		Cards: []protocol.Card{formPolicyProtocolCard("empty", "", 4, 0, 8192)},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp protocol.FilterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 0 || resp.Reason != feasibility.ReasonFormPolicy {
		t.Fatalf("empty form filter = %+v, want form_policy", resp)
	}
}

func TestExtenderFormPolicyHandlerMethod(t *testing.T) {
	h := newFormPolicyHandler(t, feasibility.FormPolicyStrict)
	if h.checker.FormPolicy != feasibility.FormPolicyStrict {
		t.Fatalf("handler form policy = %q", h.checker.FormPolicy)
	}
	rec := httptest.NewRecorder()
	h.metrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
}
