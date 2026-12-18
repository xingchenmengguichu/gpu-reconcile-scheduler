package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func mcpScoreCards(t *testing.T, args map[string]any) (map[string]float64, error) {
	t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	text, err := callTool(toolCall{Name: "score_cards", Arguments: data})
	if err != nil {
		return nil, err
	}
	var decoded struct {
		Scores []struct {
			CardID string  `json:"card_id"`
			Score  float64 `json:"score"`
		} `json:"scores"`
	}
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]float64, len(decoded.Scores))
	for _, score := range decoded.Scores {
		out[score.CardID] = score.Score
	}
	return out, nil
}

func TestMCPScoreCardsFormPolicy(t *testing.T) {
	pod := map[string]any{"id": "p", "slices": 1, "memory_mib": 1024}
	whole := map[string]any{
		"id": "whole", "form": "whole", "slice_count": 4, "used_slices": 0,
		"memory_mib": 8192, "declared_free_mib": 8192, "measured_free_mib": 8192,
	}
	timeslice := map[string]any{
		"id": "ts", "form": "timeslice", "slice_count": 4, "used_slices": 0,
		"memory_mib": 8192, "declared_free_mib": 8192, "measured_free_mib": 8192,
	}
	empty := map[string]any{
		"id": "empty", "slice_count": 4, "used_slices": 0,
		"memory_mib": 8192, "declared_free_mib": 8192, "measured_free_mib": 8192,
	}

	scores, err := mcpScoreCards(t, map[string]any{
		"pod":         pod,
		"cards":       []any{whole, timeslice, empty},
		"form_policy": "strict",
	})
	if err != nil {
		t.Fatal(err)
	}
	if scores["whole"] != 0 || scores["ts"] <= 0 || scores["empty"] != 0 {
		t.Fatalf("strict scores = %+v, want whole/empty 0 and ts > 0", scores)
	}

	legacy, err := mcpScoreCards(t, map[string]any{
		"pod":   pod,
		"cards": []any{whole, timeslice, empty},
	})
	if err != nil {
		t.Fatal(err)
	}
	explicitLegacy, err := mcpScoreCards(t, map[string]any{
		"pod":         pod,
		"cards":       []any{whole, timeslice, empty},
		"form_policy": "legacy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if legacy["whole"] <= 0 {
		t.Fatalf("default score for legacy whole card = %f, want > 0", legacy["whole"])
	}
	for id, score := range legacy {
		if explicitLegacy[id] != score {
			t.Fatalf("legacy parity mismatch for %s: %f vs %f", id, explicitLegacy[id], score)
		}
	}

	fullPod := map[string]any{"id": "full", "slices": 4, "memory_mib": 8192}
	fullScores, err := mcpScoreCards(t, map[string]any{
		"pod":         fullPod,
		"cards":       []any{whole},
		"form_policy": "strict",
	})
	if err != nil {
		t.Fatal(err)
	}
	if fullScores["whole"] <= 0 {
		t.Fatalf("strict full-card score = %f, want > 0", fullScores["whole"])
	}

	if _, err := mcpScoreCards(t, map[string]any{
		"pod":         pod,
		"cards":       []any{timeslice},
		"form_policy": "bogus",
	}); err == nil || !strings.Contains(err.Error(), "form_policy") {
		t.Fatalf("invalid form_policy err = %v", err)
	}
	if _, err := mcpScoreCards(t, map[string]any{
		"pod":         pod,
		"cards":       []any{map[string]any{"id": "bad", "form": "mig", "slice_count": 4, "memory_mib": 8192, "declared_free_mib": 8192, "measured_free_mib": 8192}},
		"form_policy": "strict",
	}); err == nil || !strings.Contains(err.Error(), "unknown form") {
		t.Fatalf("unknown form err = %v", err)
	}
}

func TestMCPToolsListAdvertisesFormPolicy(t *testing.T) {
	var input bytes.Buffer
	input.WriteString(call(1, "tools/list", map[string]any{}))
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "form_policy") {
		t.Fatalf("tools/list missing form_policy: %s", output.String())
	}
}
