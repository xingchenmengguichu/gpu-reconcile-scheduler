// Package mcp implements a small, read-only MCP server over stdio. It exposes
// the deterministic scenarios and pure decision helpers to an MCP client; it
// does not read a cluster, change configuration, or write files.
package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/version"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/config"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scenarios"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/topology"
)

const protocolVersion = "2024-11-05"

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type toolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Serve reads newline-delimited JSON-RPC requests from r and writes responses
// to w until EOF.
func Serve(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	encoder := json.NewEncoder(w)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			if err := encoder.Encode(response{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			}); err != nil {
				return err
			}
			continue
		}
		resp, ok := handle(req)
		if !ok {
			continue
		}
		if err := encoder.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func handle(req request) (response, bool) {
	base := response{JSONRPC: "2.0", ID: req.ID}
	if req.JSONRPC != "2.0" {
		base.Error = &rpcError{Code: -32600, Message: "invalid request"}
		return base, hasID(req.ID)
	}
	switch req.Method {
	case "initialize":
		base.Result = map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "gpu-reconcile-scheduler", "version": version.Version},
		}
	case "notifications/initialized":
		return response{}, false
	case "ping":
		base.Result = map[string]any{}
	case "tools/list":
		base.Result = map[string]any{"tools": tools()}
	case "tools/call":
		var call toolCall
		if err := json.Unmarshal(req.Params, &call); err != nil {
			base.Error = &rpcError{Code: -32602, Message: "invalid params"}
			break
		}
		text, err := callTool(call)
		if err != nil {
			base.Result = toolResult{Content: []textContent{{Type: "text", Text: err.Error()}}, IsError: true}
			break
		}
		base.Result = toolResult{Content: []textContent{{Type: "text", Text: text}}}
	default:
		base.Error = &rpcError{Code: -32601, Message: "method not found"}
	}
	return base, hasID(req.ID)
}

func hasID(id json.RawMessage) bool {
	return len(id) > 0 && string(id) != "null"
}

func tools() []map[string]any {
	return []map[string]any{
		{
			"name":        "list_scenarios",
			"description": "List the deterministic reference scenarios.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "run_scenario",
			"description": "Run one deterministic reference scenario and return its output.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"scenario": map[string]any{"type": "string", "description": "Scenario name or all."}},
				"required":   []string{"scenario"},
			},
		},
		{
			"name":        "explain_reconcile",
			"description": "Explain the reconciliation decision for one pod and one card.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"request_mib":       map[string]any{"type": "integer"},
					"measured_free_mib": map[string]any{"type": "integer"},
					"margin_mib":        map[string]any{"type": "integer"},
					"sample_age_ms":     map[string]any{"type": "integer"},
					"max_age_ms":        map[string]any{"type": "integer"},
				},
				"required": []string{"request_mib", "measured_free_mib", "margin_mib"},
			},
		},
		{
			"name":        "score_cards",
			"description": "Score and rank cards for a pod with the default weights.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pod":   map[string]any{"type": "object"},
					"cards": map[string]any{"type": "array"},
					"form_policy": map[string]any{
						"type":        "string",
						"description": "card form policy: empty/legacy (default) or strict.",
					},
				},
				"required": []string{"pod", "cards"},
			},
		},
		{
			"name":        "describe_config",
			"description": "Return the default public configuration.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "validate_topology",
			"description": "Validate a topology JSON declaration and report endpoint/link counts without changing state.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"topology": map[string]any{"type": "object", "description": "Topology JSON with endpoints and optional links."},
				},
				"required": []string{"topology"},
			},
		},
	}
}

func callTool(call toolCall) (string, error) {
	switch call.Name {
	case "list_scenarios":
		return marshal(map[string]any{"scenarios": scenarios.Names()})
	case "run_scenario":
		var args struct {
			Scenario string `json:"scenario"`
		}
		if err := json.Unmarshal(call.Arguments, &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		var out bytes.Buffer
		if err := scenarios.Run(args.Scenario, &out); err != nil {
			return "", err
		}
		return out.String(), nil
	case "explain_reconcile":
		var args struct {
			RequestMiB      int64 `json:"request_mib"`
			MeasuredFreeMiB int64 `json:"measured_free_mib"`
			MarginMiB       int64 `json:"margin_mib"`
			SampleAgeMillis int64 `json:"sample_age_ms"`
			MaxAgeMillis    int64 `json:"max_age_ms"`
		}
		if err := json.Unmarshal(call.Arguments, &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if args.RequestMiB < 0 || args.MeasuredFreeMiB < 0 || args.MarginMiB < 0 || args.SampleAgeMillis < 0 || args.MaxAgeMillis < 0 {
			return "", fmt.Errorf("request, memory, margin, and age values must be >= 0")
		}
		if args.MaxAgeMillis > math.MaxInt64-args.SampleAgeMillis {
			return "", fmt.Errorf("sample age and max age overflow")
		}
		now := args.MaxAgeMillis + args.SampleAgeMillis
		stamp := args.MaxAgeMillis
		if stamp <= 0 {
			stamp = 1
		}
		gate := reconcile.Gate{
			MarginMiB:    args.MarginMiB,
			MaxAgeMillis: args.MaxAgeMillis,
			NowMillis:    now,
		}
		decision := gate.Check(model.Pod{MemoryMiB: args.RequestMiB}, model.Card{
			MemoryMiB: args.MeasuredFreeMiB, MeasuredFreeMiB: args.MeasuredFreeMiB, MeasuredAtMillis: stamp,
		})
		return marshal(map[string]any{"admit": decision.Admit, "reason": decision.Reason})
	case "score_cards":
		var args struct {
			FormPolicy string `json:"form_policy"`
			Pod        struct {
				ID        string `json:"id"`
				Slices    int    `json:"slices"`
				MemoryMiB int64  `json:"memory_mib"`
				Priority  int    `json:"priority"`
				Tenant    string `json:"tenant"`
				Sensitive bool   `json:"sensitive"`
			} `json:"pod"`
			Cards []struct {
				ID              string `json:"id"`
				Node            string `json:"node"`
				Form            string `json:"form"`
				SliceCount      int    `json:"slice_count"`
				UsedSlices      int    `json:"used_slices"`
				MemoryMiB       int64  `json:"memory_mib"`
				DeclaredFreeMiB int64  `json:"declared_free_mib"`
				MeasuredFreeMiB int64  `json:"measured_free_mib"`
				MeasuredUsedMiB int64  `json:"measured_used_mib"`
			} `json:"cards"`
		}
		if err := json.Unmarshal(call.Arguments, &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if len(args.Cards) > 1000 {
			return "", fmt.Errorf("too many cards: %d (limit 1000)", len(args.Cards))
		}
		if args.Pod.Slices < 0 || args.Pod.MemoryMiB < 0 {
			return "", fmt.Errorf("pod slices and memory must be >= 0")
		}
		formPolicy := feasibility.FormPolicy(args.FormPolicy)
		if err := formPolicy.Validate(); err != nil {
			return "", fmt.Errorf("form_policy: %w", err)
		}
		for _, c := range args.Cards {
			if c.SliceCount < 0 || c.UsedSlices < 0 || c.UsedSlices > c.SliceCount || c.MemoryMiB < 0 || c.DeclaredFreeMiB < 0 ||
				c.MeasuredFreeMiB < 0 || c.MeasuredUsedMiB < 0 || c.DeclaredFreeMiB > c.MemoryMiB ||
				!model.ValidMemorySplit(c.MemoryMiB, c.MeasuredFreeMiB, c.MeasuredUsedMiB) {
				return "", fmt.Errorf("card %q has invalid values", c.ID)
			}
			if c.Form != "" {
				switch model.Form(c.Form) {
				case model.FormTimeSlice, model.FormVGPU, model.FormWhole:
				default:
					return "", fmt.Errorf("card %q has unknown form %q", c.ID, c.Form)
				}
			}
		}
		pod := model.Pod{
			ID: args.Pod.ID, Slices: args.Pod.Slices, MemoryMiB: args.Pod.MemoryMiB,
			Priority: args.Pod.Priority, Tenant: args.Pod.Tenant, Sensitive: args.Pod.Sensitive,
		}
		scorer := scoring.Scorer{Weights: scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}, FormPolicy: formPolicy}
		type scored struct {
			CardID string  `json:"card_id"`
			Score  float64 `json:"score"`
		}
		out := make([]scored, 0, len(args.Cards))
		for _, c := range args.Cards {
			card := model.Card{
				ID: c.ID, Node: c.Node, Form: model.Form(c.Form),
				SliceCount: c.SliceCount, UsedSlices: c.UsedSlices, MemoryMiB: c.MemoryMiB,
				DeclaredFreeMiB: c.DeclaredFreeMiB, MeasuredFreeMiB: c.MeasuredFreeMiB,
				MeasuredUsedMiB: c.MeasuredUsedMiB,
			}
			out = append(out, scored{CardID: card.ID, Score: scorer.Score(pod, card)})
		}
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].Score == out[j].Score {
				return out[i].CardID < out[j].CardID
			}
			return out[i].Score > out[j].Score
		})
		return marshal(map[string]any{"scores": out})
	case "describe_config":
		return marshal(config.Default())
	case "validate_topology":
		var args struct {
			Topology json.RawMessage `json:"topology"`
		}
		if err := json.Unmarshal(call.Arguments, &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if len(bytes.TrimSpace(args.Topology)) == 0 || string(bytes.TrimSpace(args.Topology)) == "null" {
			return "", fmt.Errorf("topology is required")
		}
		spec, err := topology.DecodeSpec(args.Topology)
		if err != nil {
			return "", err
		}
		return marshal(map[string]any{
			"valid":     true,
			"endpoints": len(spec.Endpoints),
			"links":     len(spec.Links),
		})
	default:
		return "", fmt.Errorf("unknown tool %q", call.Name)
	}
}

func marshal(value any) (string, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}
