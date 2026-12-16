package upstreamcomparison

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestManifestSchemaHasRequiredRunFields(t *testing.T) {
	data, err := os.ReadFile("manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Required   []string       `json:"required"`
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"scheduler", "version", "image", "chart", "hardware", "workload",
		"config", "runs", "metrics", "operator", "rawLogs",
	}
	required := make(map[string]bool, len(schema.Required))
	for _, field := range schema.Required {
		required[field] = true
	}
	for _, field := range want {
		if !required[field] {
			t.Errorf("schema does not require %q", field)
		}
		if _, ok := schema.Properties[field]; !ok {
			t.Errorf("schema does not describe %q", field)
		}
	}
}

func TestUpstreamResultTableStaysEmpty(t *testing.T) {
	data, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	marker := "| Scheduler | Placement rate | Startup failures | Completion | Deadline misses | p95 latency |"
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatal("README result table marker missing")
	}
	rest := text[start:]
	lines := strings.Split(rest, "\n")
	if len(lines) < 6 {
		t.Fatal("README result table is incomplete")
	}
	for _, line := range lines[2:5] {
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 6 {
			t.Fatalf("unexpected result row %q", line)
		}
		for _, cell := range cells[1:] {
			if strings.TrimSpace(cell) != "—" && strings.TrimSpace(cell) != "-" {
				t.Fatalf("upstream result table has a filled value without a run bundle: %q", line)
			}
		}
	}
}

func TestRunbookNamesAllManifestFields(t *testing.T) {
	runbook, err := os.ReadFile("runbook.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(runbook)
	for _, field := range []string{
		"scheduler", "version", "image", "chart", "hardware", "workload",
		"config", "runs", "metrics", "operator", "rawLogs",
	} {
		key := `"` + field + `":`
		if !strings.Contains(text, key) {
			t.Errorf("runbook manifest example is missing JSON field %s", key)
		}
	}
}
