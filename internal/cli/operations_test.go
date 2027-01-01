package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/internal/operations"
)

func TestOperationsListAndShow(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "operations.jsonl")
	exit := 0
	if err := operations.Append(logPath, operations.Record{
		ID: "cli-1", Source: "cli", Actor: "local-cli", Role: "operator",
		Scope: "catalog", Action: "catalog.query", Target: "node-a",
		StartedAtMS: 1000, EndedAtMS: 1100, Status: "ok", ExitStatus: &exit,
		Output: []string{"catalog line"},
	}, operations.DefaultMaxLogBytes); err != nil {
		t.Fatal(err)
	}
	if err := operations.Append(logPath, operations.Record{
		ID: "api-1", Source: "api", Actor: "owner", Role: "api",
		Action: "POST reserve", Target: "lease-1", StartedAtMS: 2000, EndedAtMS: 2000,
		Status: "error", Error: "conflict",
	}, operations.DefaultMaxLogBytes); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"operations", "list", "-operations-log", logPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("list code = %d, stderr = %s", code, stderr.String())
	}
	for _, want := range []string{"Showing 2 of 2 operation record(s)", "api-1", "cli-1", "SOURCE", "ACTION", "EXIT"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("list output missing %q:\n%s", want, stdout.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"operations", "list", "-operations-log", logPath, "-source", "cli", "-json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("list json code = %d, stderr = %s", code, stderr.String())
	}
	var page struct {
		Records []operations.Record `json:"records"`
		Total   int                 `json:"total"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Records) != 1 || page.Records[0].ID != "cli-1" {
		t.Fatalf("filtered list = %+v", page)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"operations", "show", "-operations-log", logPath, "cli-1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("show code = %d, stderr = %s", code, stderr.String())
	}
	for _, want := range []string{"id: cli-1", "action: catalog.query", "output:", "catalog line"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("show output missing %q:\n%s", want, stdout.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"operations", "show", "-operations-log", logPath, "missing"}, &stdout, &stderr); code != 1 {
		t.Fatalf("missing show code = %d, want 1", code)
	}
}

func TestOperationsValidationAndErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"operations"}, &stdout, &stderr); code != 2 {
		t.Fatalf("operations with no subcommand code = %d, want 2", code)
	}
	for _, args := range [][]string{
		{"operations", "unknown"},
		{"operations", "list"},
		{"operations", "list", "-operations-log", "x", "-source", "bad"},
		{"operations", "list", "-operations-log", "x", "-limit", "0"},
		{"operations", "show", "-operations-log", "x"},
		{"operations", "show", "-operations-log", "x", "a", "b"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := Run(args, &stdout, &stderr); code != 2 {
			t.Errorf("Run(%v) code = %d, want 2; stderr=%s", args, code, stderr.String())
		}
	}
	if code := Run([]string{"operations", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("operations -h code = %d", code)
	}
}
