package extender

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/api/protocol"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/metrics"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scheduling"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

func policyTestTopology(t *testing.T, ids ...string) *topology.Topology {
	t.Helper()
	spec := topology.Spec{}
	for _, id := range ids {
		node := "node-" + id[len(id)-1:]
		spec.Endpoints = append(spec.Endpoints, topology.Endpoint{
			ID: id, Node: node, Switch: "switch-0", Rack: "rack-0", Domain: "domain-0",
		})
	}
	compiled, err := topology.New(spec)
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func policyTestPrioritizeRequest() protocol.PrioritizeRequest {
	return protocol.PrioritizeRequest{
		Pod: protocol.Pod{ID: "pod", Slices: 1, MemoryMiB: 1024},
		Cards: []protocol.Card{
			{ID: "card-a", Node: "node-a", SliceCount: 4, UsedSlices: 3, MemoryMiB: 8192, DeclaredFreeMiB: 2048, MeasuredFreeMiB: 2048, MeasuredUsedMiB: 6144},
			{ID: "card-b", Node: "node-b", SliceCount: 4, UsedSlices: 1, MemoryMiB: 8192, DeclaredFreeMiB: 7168, MeasuredFreeMiB: 7168, MeasuredUsedMiB: 1024},
		},
	}
}

func decodePrioritize(t *testing.T, rec *bytes.Buffer) protocol.PrioritizeResponse {
	t.Helper()
	var resp protocol.PrioritizeResponse
	if err := json.Unmarshal(rec.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestExtenderPolicyZeroWeightsMatchesLegacy(t *testing.T) {
	topo := policyTestTopology(t, "card-a", "card-b")
	request := policyTestPrioritizeRequest()

	legacy := newTestHandler()
	legacyRec := post(t, legacy.prioritize, request)
	policyZero := newTestHandler()
	if err := policyZero.ConfigurePolicy(topo, scheduling.Weights{}); err != nil {
		t.Fatal(err)
	}
	zeroRec := post(t, policyZero.prioritize, request)
	if legacyRec.Code != http.StatusOK || zeroRec.Code != http.StatusOK {
		t.Fatalf("status legacy=%d zero=%d", legacyRec.Code, zeroRec.Code)
	}
	if !bytes.Equal(legacyRec.Body.Bytes(), zeroRec.Body.Bytes()) {
		t.Fatalf("card prioritize changed with zero weights:\nlegacy=%s\nzero=%s", legacyRec.Body.String(), zeroRec.Body.String())
	}

	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 3, 8192, 2048, 6144),
		standardCard("card-b", "node-b", 1, 8192, 7168, 1024),
	})
	stdLegacy := standardHandler(t, path).Mux()
	stdZeroHandler := standardHandler(t, path)
	if err := stdZeroHandler.ConfigurePolicy(topo, scheduling.Weights{}); err != nil {
		t.Fatal(err)
	}
	stdZero := stdZeroHandler.Mux()
	body := map[string]any{"Pod": gpuPod("pod", 1, 1024), "NodeNames": []string{"node-a", "node-b"}}
	legacyStd := postPath(t, stdLegacy, "/extender/prioritize", body)
	zeroStd := postPath(t, stdZero, "/extender/prioritize", body)
	if legacyStd.Code != http.StatusOK || zeroStd.Code != http.StatusOK {
		t.Fatalf("standard status legacy=%d zero=%d", legacyStd.Code, zeroStd.Code)
	}
	if !bytes.Equal(legacyStd.Body.Bytes(), zeroStd.Body.Bytes()) {
		t.Fatalf("standard prioritize changed with zero weights:\nlegacy=%s\nzero=%s", legacyStd.Body.String(), zeroStd.Body.String())
	}
}

func TestExtenderPolicyOptInSelection(t *testing.T) {
	topo := policyTestTopology(t, "card-a", "card-b")
	request := policyTestPrioritizeRequest()

	legacy := newTestHandler()
	legacyResp := decodePrioritize(t, post(t, legacy.prioritize, request).Body)
	if len(legacyResp.Scores) != 2 || legacyResp.Scores[0].CardID != "card-a" {
		t.Fatalf("legacy order = %+v, want card-a first", legacyResp.Scores)
	}

	h := newTestHandler()
	if err := h.ConfigurePolicy(topo, scheduling.Weights{Fragmentation: 100}); err != nil {
		t.Fatal(err)
	}
	var first []byte
	for i := 0; i < 3; i++ {
		rec := post(t, h.prioritize, request)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		resp := decodePrioritize(t, rec.Body)
		if len(resp.Scores) != 2 || resp.Scores[0].CardID != "card-b" || resp.Scores[0].Score <= resp.Scores[1].Score {
			t.Fatalf("policy order = %+v, want card-b first", resp.Scores)
		}
		for _, score := range resp.Scores {
			if score.Score < 0 || score.Score > 100 {
				t.Fatalf("score %v outside 0..100", score.Score)
			}
		}
		if first == nil {
			first = append([]byte(nil), rec.Body.Bytes()...)
		} else if !bytes.Equal(first, rec.Body.Bytes()) {
			t.Fatalf("priority response is not deterministic:\n%s\n%s", first, rec.Body.Bytes())
		}
	}

	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 3, 8192, 2048, 6144),
		standardCard("card-b", "node-b", 1, 8192, 7168, 1024),
	})
	std := standardHandler(t, path)
	if err := std.ConfigurePolicy(topo, scheduling.Weights{Fragmentation: 100}); err != nil {
		t.Fatal(err)
	}
	rec := postPath(t, std.Mux(), "/extender/prioritize", map[string]any{
		"Pod":       gpuPod("pod", 1, 1024),
		"NodeNames": []string{"node-a", "node-b"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("standard status = %d: %s", rec.Code, rec.Body.String())
	}
	var scores HostPriorityList
	if err := json.Unmarshal(rec.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 2 || scores[0].Host != "node-b" || scores[0].Score <= scores[1].Score {
		t.Fatalf("standard policy order = %+v, want node-b first", scores)
	}
	if scores[0].Score > MaxExtenderPriority || scores[1].Score < 0 {
		t.Fatalf("standard scores outside bounds: %+v", scores)
	}
}

func TestExtenderPolicyFailClosed(t *testing.T) {
	topo := policyTestTopology(t, "card-a", "card-b")
	missing := policyTestTopology(t, "card-a")
	request := policyTestPrioritizeRequest()

	t.Run("topology missing mapping card", func(t *testing.T) {
		h := newTestHandler()
		if err := h.ConfigurePolicy(missing, scheduling.Weights{Fragmentation: 1}); err != nil {
			t.Fatal(err)
		}
		rec := post(t, h.prioritize, request)
		if rec.Code != http.StatusInternalServerError || rec.Body.Len() == 0 {
			t.Fatalf("status = %d body = %q, want 500 with error", rec.Code, rec.Body.String())
		}
	})
	t.Run("topology missing mapping standard", func(t *testing.T) {
		path := standardSnapshot(t, []map[string]any{
			standardCard("card-a", "node-a", 3, 8192, 2048, 6144),
			standardCard("card-b", "node-b", 1, 8192, 7168, 1024),
		})
		h := standardHandler(t, path)
		if err := h.ConfigurePolicy(missing, scheduling.Weights{Fragmentation: 1}); err != nil {
			t.Fatal(err)
		}
		rec := postPath(t, h.Mux(), "/extender/prioritize", map[string]any{
			"Pod":       gpuPod("pod", 1, 1024),
			"NodeNames": []string{"node-a", "node-b"},
		})
		if rec.Code != http.StatusServiceUnavailable || rec.Body.Len() == 0 {
			t.Fatalf("status = %d body = %q, want 503 with error", rec.Code, rec.Body.String())
		}
	})
	t.Run("invalid policy configuration", func(t *testing.T) {
		h := NewHandler(reconcile.Gate{}, metrics.New())
		if err := h.ConfigurePolicy(nil, scheduling.Weights{Fragmentation: 1}); err == nil {
			t.Fatal("positive weight without topology was accepted")
		}
		if err := h.ConfigurePolicy(topo, scheduling.Weights{Topology: -1}); err == nil {
			t.Fatal("negative weight was accepted")
		}
		var zero topology.Topology
		if err := h.ConfigurePolicy(&zero, scheduling.Weights{}); err == nil {
			t.Fatal("invalid topology pointer was accepted")
		}
		if err := h.ConfigurePolicy(topo, scheduling.Weights{}); err != nil {
			t.Fatalf("valid zero policy rejected: %v", err)
		}
	})
}

func TestStandardPrioritizePolicyHonorsStrictFormPolicy(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		formStandardCard("card-whole", "node-whole", "whole", 0, 8192, 8192, 0),
		formStandardCard("card-ts", "node-ts", "timeslice", 0, 8192, 8192, 0),
	})
	topo, err := topology.New(topology.Spec{Endpoints: []topology.Endpoint{
		{ID: "card-whole", Node: "node-whole", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
		{ID: "card-ts", Node: "node-ts", Switch: "switch-0", Rack: "rack-0", Domain: "domain-0"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h := standardHandler(t, path)
	if err := h.ConfigureFormPolicy(feasibility.FormPolicyStrict); err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigurePolicy(topo, scheduling.Weights{Fragmentation: 100}); err != nil {
		t.Fatal(err)
	}
	rec := postPath(t, h.Mux(), "/extender/prioritize", map[string]any{
		"Pod":       gpuPod("partial", 1, 1024),
		"NodeNames": []string{"node-whole", "node-ts"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("prioritize status = %d: %s", rec.Code, rec.Body.String())
	}
	var scores HostPriorityList
	if err := json.Unmarshal(rec.Body.Bytes(), &scores); err != nil {
		t.Fatal(err)
	}
	if len(scores) != 1 || scores[0].Host != "node-ts" || scores[0].Score <= 0 {
		t.Fatalf("strict policy prioritize = %+v, want only node-ts", scores)
	}
}

func TestStandardPrioritizePolicyRejectsMalformedInventoryCard(t *testing.T) {
	path := standardSnapshot(t, []map[string]any{
		standardCard("card-a", "node-a", 3, 8192, 2048, 6144),
		standardCard("card-b", "node-b", 1, 8192, 9000, 1024),
	})
	topo := policyTestTopology(t, "card-a", "card-b")
	h := standardHandler(t, path)
	if err := h.ConfigurePolicy(topo, scheduling.Weights{Fragmentation: 100}); err != nil {
		t.Fatal(err)
	}
	rec := postPath(t, h.Mux(), "/extender/prioritize", map[string]any{
		"Pod":       gpuPod("pod", 1, 1024),
		"NodeNames": []string{"node-a"},
	})
	if rec.Code != http.StatusServiceUnavailable || rec.Body.Len() == 0 {
		t.Fatalf("malformed inventory policy status = %d body = %q, want 503", rec.Code, rec.Body.String())
	}
}

func TestRunPolicyValidation(t *testing.T) {
	topo := policyTestTopology(t, "card-a", "card-b")
	badFile := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badFile, []byte(`{"endpoints":[{"id":"card-a"}],"extra":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		opts Options
	}{
		{name: "missing topology", opts: Options{FragmentationWeight: 1}},
		{name: "negative weight", opts: Options{Topology: topo, TopologyWeight: -1}},
		{name: "both topology sources", opts: Options{Topology: topo, TopologyFile: badFile}},
		{name: "bad topology file", opts: Options{TopologyFile: badFile}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			opts.Addr = "127.0.0.1:0"
			if err := Run(opts); err == nil {
				t.Fatal("Run accepted invalid topology policy options")
			}
		})
	}
}
