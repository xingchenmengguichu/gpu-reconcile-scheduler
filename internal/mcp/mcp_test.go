package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func call(id int, method string, params any) string {
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	return string(payload) + "\n"
}

func TestServe(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "initialize", map[string]any{}))
	input.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
	input.WriteString(call(2, "tools/list", map[string]any{}))
	input.WriteString(call(3, "tools/call", map[string]any{
		"name":      "run_scenario",
		"arguments": map[string]any{"scenario": "ledger"},
	}))
	input.WriteString(call(4, "ping", map[string]any{}))

	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(&output)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 4 {
		t.Fatalf("responses = %d, want 4:\n%s", len(lines), output.String())
	}
	if !strings.Contains(lines[1], "list_scenarios") {
		t.Fatalf("tools/list response is missing tools: %s", lines[1])
	}
	if !strings.Contains(lines[2], "scenario=ledger") {
		t.Fatalf("run_scenario response is missing output: %s", lines[2])
	}
}

func TestExplainReconcile(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "tools/call", map[string]any{
		"name": "explain_reconcile",
		"arguments": map[string]any{
			"request_mib":       4096,
			"measured_free_mib": 4096,
			"margin_mib":        512,
			"sample_age_ms":     1000,
			"max_age_ms":        10000,
		},
	}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "measured_shortfall") {
		t.Fatalf("unexpected response: %s", output.String())
	}
}

func TestUnknownMethod(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "missing", map[string]any{}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "method not found") {
		t.Fatalf("unexpected response: %s", output.String())
	}
}

func TestExplainRejectsNegativeValues(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "tools/call", map[string]any{
		"name": "explain_reconcile",
		"arguments": map[string]any{
			"request_mib":       -1,
			"measured_free_mib": 4096,
			"margin_mib":        512,
		},
	}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"isError":true`) {
		t.Fatalf("unexpected response: %s", output.String())
	}
}

func TestScoreCardsRejectsInvalidCard(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "tools/call", map[string]any{
		"name": "score_cards",
		"arguments": map[string]any{
			"pod": map[string]any{"id": "p", "slices": 1, "memory_mib": 1024},
			"cards": []map[string]any{{
				"id": "card-0", "slice_count": 4, "used_slices": 5,
				"memory_mib": 8192, "declared_free_mib": 8192, "measured_free_mib": 8192,
			}},
		},
	}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "invalid values") || !strings.Contains(output.String(), `"isError":true`) {
		t.Fatalf("unexpected response: %s", output.String())
	}
}

func TestMCPRejectsOverflowAndMalformedCards(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{
			name: "age overflow",
			params: map[string]any{
				"name": "explain_reconcile",
				"arguments": map[string]any{
					"request_mib": 1024, "measured_free_mib": 4096, "margin_mib": 512,
					"sample_age_ms": 1, "max_age_ms": math.MaxInt64,
				},
			},
			want: "overflow",
		},
		{
			name: "inconsistent memory split",
			params: map[string]any{
				"name": "score_cards",
				"arguments": map[string]any{
					"pod": map[string]any{"id": "p", "slices": 1, "memory_mib": 1024},
					"cards": []map[string]any{{
						"id": "card-0", "slice_count": 4, "used_slices": 1,
						"memory_mib": 8192, "declared_free_mib": 8192,
						"measured_free_mib": 7000, "measured_used_mib": 2000,
					}},
				},
			},
			want: "invalid values",
		},
		{
			name: "unknown form",
			params: map[string]any{
				"name": "score_cards",
				"arguments": map[string]any{
					"pod": map[string]any{"id": "p", "slices": 1, "memory_mib": 1024},
					"cards": []map[string]any{{
						"id": "card-0", "form": "mig", "slice_count": 4, "used_slices": 1,
						"memory_mib": 8192, "declared_free_mib": 8192,
						"measured_free_mib": 7168, "measured_used_mib": 1024,
					}},
				},
			},
			want: "unknown form",
		},
	}
	for _, tc := range cases {
		var input bytes.Buffer
		input.WriteString(call(1, "tools/call", tc.params))
		var output bytes.Buffer
		if err := Serve(&input, &output); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), tc.want) || !strings.Contains(output.String(), `"isError":true`) {
			t.Fatalf("%s: output = %s, want error containing %q", tc.name, output.String(), tc.want)
		}
	}
}

func TestScoreCardsValid(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "tools/call", map[string]any{
		"name": "score_cards",
		"arguments": map[string]any{
			"pod": map[string]any{"id": "p", "slices": 1, "memory_mib": 1024},
			"cards": []map[string]any{{
				"id": "card-0", "form": "timeslice", "slice_count": 4, "used_slices": 1,
				"memory_mib": 8192, "declared_free_mib": 7168,
				"measured_free_mib": 7168, "measured_used_mib": 1024,
			}},
		},
	}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "card-0") || !strings.Contains(output.String(), "scores") || strings.Contains(output.String(), `"isError":true`) {
		t.Fatalf("unexpected response: %s", output.String())
	}
}

func TestValidateTopologyTool(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "tools/call", map[string]any{
		"name": "validate_topology",
		"arguments": map[string]any{
			"topology": map[string]any{
				"endpoints": []map[string]any{
					{"id": "card-0", "node": "node-0", "switch": "switch-0", "rack": "rack-0", "domain": "domain-0"},
					{"id": "card-1", "node": "node-0", "switch": "switch-0", "rack": "rack-0", "domain": "domain-0"},
				},
				"links": []map[string]any{{"a": "card-0", "b": "card-1", "class": "pcie"}},
			},
		},
	}))
	input.WriteString(call(2, "tools/call", map[string]any{
		"name": "validate_topology",
		"arguments": map[string]any{
			"topology": map[string]any{
				"endpoints": []map[string]any{
					{"id": "card-0", "node": "node-0", "switch": "switch-0", "rack": "rack-0", "domain": "domain-0", "extra": true},
				},
			},
		},
	}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("responses = %d: %s", len(lines), output.String())
	}
	for _, want := range []string{`\"endpoints\": 2`, `\"links\": 1`, `\"valid\": true`} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("valid response = %s, want %q", lines[0], want)
		}
	}
	if !strings.Contains(lines[1], `"isError":true`) {
		t.Fatalf("invalid topology response = %s", lines[1])
	}
}

func TestToolsListIncludesTopologyValidation(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "tools/list", map[string]any{}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "validate_topology") {
		t.Fatalf("tools/list missing validate_topology: %s", output.String())
	}
}
