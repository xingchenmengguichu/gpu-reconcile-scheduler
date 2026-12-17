package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestPlan(t *testing.T) {
	cards := []model.Card{
		{ID: "card-1", Node: "node-0", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192},
		{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192},
	}
	original := append([]model.Card(nil), cards...)
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		{ID: "pod-1", Slices: 1, MemoryMiB: 2048},
		{ID: "pod-2", Slices: 1, MemoryMiB: 2048},
	}
	placements, err := plan(cards, pods)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-1"},
	}
	if !reflect.DeepEqual(placements, want) {
		t.Fatalf("placements = %+v, want %+v", placements, want)
	}
	if !reflect.DeepEqual(cards, original) {
		t.Fatalf("input cards were mutated: %+v", cards)
	}
}

func TestPlanUsesDeclaredCapacity(t *testing.T) {
	cards := []model.Card{
		{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 0},
	}
	pods := []model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 4096}}
	placements, err := plan(cards, pods)
	if err != nil {
		t.Fatal(err)
	}
	if len(placements) != 1 || placements[0].CardID != "card-0" {
		t.Fatalf("placements = %+v", placements)
	}
}

func TestPlanUnschedulable(t *testing.T) {
	cards := []model.Card{
		{ID: "card-0", Node: "node-0", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192},
	}
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
	}
	_, err := plan(cards, pods)
	if err == nil {
		t.Fatal("expected an unschedulable error")
	}
	if !strings.Contains(err.Error(), "pod-1") {
		t.Fatalf("error does not name the pod: %v", err)
	}
}

const validRequest = `{
  "cards": [{"id": "card-0", "node": "node-0", "slice_count": 2, "memory_mib": 8192, "declared_free_mib": 8192}],
  "pods": [{"id": "pod-0", "slices": 1, "memory_mib": 2048}]
}`

func TestRunAcceptsStrictRequestFromFileAndStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(path, []byte(validRequest), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args  []string
		stdin string
	}{
		"file":  {args: []string{"-input", path}},
		"stdin": {stdin: validRequest},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, strings.NewReader(tc.stdin), &stdout, &stderr)
			if code != 0 {
				t.Fatalf("run exit = %d, stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), `"card_id":"card-0"`) {
				t.Fatalf("stdout = %q, want placement on card-0", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestRunRejectsUnknownAndTrailingJSON(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"unknown top-level": {body: `{"cards":[],"pods":[],"extra":1}`, want: "unknown field"},
		"unknown card field": {
			body: `{"cards":[{"id":"card-0","node":"node-0","bogus":true}],"pods":[]}`,
			want: "unknown field",
		},
		"unknown pod field": {
			body: `{"cards":[],"pods":[{"id":"pod-0","slices":1,"memory_mib":1024,"extra":"x"}]}`,
			want: "unknown field",
		},
		"second JSON value": {
			body: validRequest + "\n" + `{"cards":[],"pods":[]}`,
			want: "one JSON object",
		},
		"trailing garbage": {body: validRequest + " trailing", want: "decode request"},
		"empty body":       {body: " \n", want: "empty"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(nil, strings.NewReader(tc.body), &stdout, &stderr)
			if code != 1 {
				t.Fatalf("run exit = %d, want 1; stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}

func TestRunHelpAndFlagErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-h"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("-h exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "-input") {
		t.Fatalf("help output = %q, want -input usage", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("help stdout = %q, want empty", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-unknown"}, nil, &stdout, &stderr); code != 2 {
		t.Fatalf("unknown flag exit = %d, want 2; stderr = %q", code, stderr.String())
	}
}
