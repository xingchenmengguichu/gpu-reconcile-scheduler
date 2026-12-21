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
		"duplicate top-level": {
			body: `{"cards":[],"cards":[],"pods":[]}`,
			want: "duplicate JSON key",
		},
		"duplicate card field": {
			body: `{"cards":[{"id":"card-0","id":"card-1"}],"pods":[]}`,
			want: "duplicate JSON key",
		},
		"duplicate pod case": {
			body: `{"cards":[],"pods":[{"id":"pod-0","Id":"pod-1"}]}`,
			want: "duplicate JSON key",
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

func TestLayoutModePlace(t *testing.T) {
	body := `{
	  "operation": "place",
	  "catalog": {
	    "name": "mixed", "compute_slices": 7, "memory_mib": 81920,
	    "profiles": [
	      {"name": "1g", "slices": 1, "memory_mib": 1024, "align": 1, "max_per_gpu": 7},
	      {"name": "3g", "slices": 4, "memory_mib": 4096, "align": 4, "max_per_gpu": 1},
	      {"name": "3g.unaligned", "slices": 3, "memory_mib": 3072, "align": 1, "max_per_gpu": 2}
	    ]
	  },
	  "layouts": [
	    {"gpu": "gpu0", "instances": [
	      {"id": "gpu0/1g/0", "gpu": "gpu0", "profile": "1g", "start": 0, "state": "ready"}
	    ]}
	  ],
	  "profile": "3g.unaligned"
	}`
	var stdout, stderr bytes.Buffer
	code := run([]string{"-mode", "layout"}, strings.NewReader(body), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run exit = %d, stderr = %q", code, stderr.String())
	}
	want := `{"operation":"place","placement":{"gpu":"gpu0","profile":"3g.unaligned","start":1}}`
	if strings.TrimSpace(stdout.String()) != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}

	// The aligned profile cannot start at slice 1 and only starts at 0 or 4;
	// both conflict with the instance at 0, so the planner fails closed.
	aligned := strings.Replace(body, `"profile": "3g.unaligned"`, `"profile": "3g"`, 1)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"-mode", "layout"}, strings.NewReader(aligned), &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "no zero-destruction placement") {
		t.Fatalf("aligned exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// The largest free span wins across cards.
	layouts := `{
	  "operation": "place",
	  "catalog": {
	    "name": "a100", "compute_slices": 7, "memory_mib": 81920,
	    "profiles": [
	      {"name": "1g", "slices": 1, "memory_mib": 10240, "align": 1, "max_per_gpu": 7},
	      {"name": "2g", "slices": 2, "memory_mib": 20480, "align": 2, "max_per_gpu": 3}
	    ]
	  },
	  "layouts": [
	    {"gpu": "gpu1", "instances": []},
	    {"gpu": "gpu0", "instances": [
	      {"id": "gpu0/1g/0", "gpu": "gpu0", "profile": "1g", "start": 0, "state": "ready"}
	    ]}
	  ],
	  "profile": "2g"
	}`
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"-mode", "layout"}, strings.NewReader(layouts), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), `"gpu":"gpu1"`) || !strings.Contains(stdout.String(), `"start":0`) {
		t.Fatalf("span exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestLayoutModeRepartition(t *testing.T) {
	base := `{
	  "operation": "repartition",
	  "catalog": {
	    "name": "a100", "compute_slices": 7, "memory_mib": 81920,
	    "profiles": [
	      {"name": "1g", "slices": 1, "memory_mib": 10240, "align": 1, "max_per_gpu": 7},
	      {"name": "2g", "slices": 2, "memory_mib": 20480, "align": 2, "max_per_gpu": 3},
	      {"name": "7g", "slices": 7, "memory_mib": 81920, "align": 7, "max_per_gpu": 1}
	    ]
	  },
	  "layouts": [
	    {"gpu": "gpu0", "instances": [
	      {"id": "gpu0/1g/0", "gpu": "gpu0", "profile": "1g", "start": 0, "state": "ready"},
	      {"id": "gpu0/1g/1", "gpu": "gpu0", "profile": "1g", "start": 1, "state": "ready"},
	      {"id": "gpu0/1g/2", "gpu": "gpu0", "profile": "1g", "start": 2, "state": "ready"},
	      {"id": "gpu0/1g/3", "gpu": "gpu0", "profile": "1g", "start": 3, "state": "ready"},
	      {"id": "gpu0/1g/4", "gpu": "gpu0", "profile": "1g", "start": 4, "state": "ready"},
	      {"id": "gpu0/1g/5", "gpu": "gpu0", "profile": "1g", "start": 5, "state": "ready"}
	    ]}
	  ],
	  "profile": "2g",
	  "in_use": ["gpu0/1g/0"]
	}`
	var stdout, stderr bytes.Buffer
	code := run([]string{"-mode", "layout"}, strings.NewReader(base), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("repartition exit=%d stderr=%q", code, stderr.String())
	}
	want := `{"operation":"repartition","repartition":{"gpu":"gpu0","profile":"2g","start":2,"destroy":["gpu0/1g/2","gpu0/1g/3"],"no_op":false}}`
	if strings.TrimSpace(stdout.String()) != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}

	// No-op when the profile already fits, even if every instance is in use.
	noop := strings.Replace(base, `"profile": "2g"`, `"profile": "1g"`, 1)
	noop = strings.Replace(noop, `"in_use": ["gpu0/1g/0"]`, `"in_use": ["gpu0/1g/0","gpu0/1g/1","gpu0/1g/2","gpu0/1g/3","gpu0/1g/4","gpu0/1g/5"]`, 1)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"-mode", "layout"}, strings.NewReader(noop), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), `"destroy":[]`) || !strings.Contains(stdout.String(), `"no_op":true`) {
		t.Fatalf("no-op exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// All instances protected and a larger target fails closed.
	allInUse := strings.Replace(base, `"in_use": ["gpu0/1g/0"]`, `"in_use": ["gpu0/1g/0","gpu0/1g/1","gpu0/1g/2","gpu0/1g/3","gpu0/1g/4","gpu0/1g/5"]`, 1)
	allInUse = strings.Replace(allInUse, `"profile": "2g"`, `"profile": "7g"`, 1)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"-mode", "layout"}, strings.NewReader(allInUse), &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "no repartition plan") {
		t.Fatalf("impossible exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestLayoutModeStrictJSONAndValidation(t *testing.T) {
	valid := `{
	  "operation": "place",
	  "catalog": {
	    "name": "a100", "compute_slices": 7, "memory_mib": 81920,
	    "profiles": [
	      {"name": "1g", "slices": 1, "memory_mib": 10240, "align": 1, "max_per_gpu": 7}
	    ]
	  },
	  "layouts": [{"gpu": "gpu0", "instances": []}],
	  "profile": "1g"
	}`
	if code := run([]string{"-mode", "layout"}, strings.NewReader(valid), &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatalf("valid layout request exit = %d, want 0", code)
	}
	cases := map[string]struct {
		body string
		want string
	}{
		"unknown top-level": {body: `{"operation":"place","catalog":{},"layouts":[],"profile":"1g","extra":1}`, want: "unknown field"},
		"unknown catalog": {
			body: `{"operation":"place","catalog":{"name":"a","compute_slices":1,"memory_mib":1,"profiles":[],"bogus":1},"layouts":[],"profile":"1g"}`,
			want: "unknown field",
		},
		"trailing value": {body: valid + "\n" + valid, want: "one JSON object"},
		"duplicate profile": {
			body: strings.Replace(valid, `"profile": "1g"`, `"profile": "1g", "profile": "1g"`, 1),
			want: "duplicate JSON key",
		},
		"duplicate catalog field": {
			body: strings.Replace(valid, `"compute_slices": 7`, `"compute_slices": 7, "compute_slices": 7`, 1),
			want: "duplicate JSON key",
		},
		"trailing garbage": {body: valid + " tail", want: "decode request"},
		"empty body":       {body: " \n", want: "empty"},
		"missing catalog":  {body: `{"operation":"place","layouts":[],"profile":"1g"}`, want: "catalog is required"},
		"bad operation": {
			body: strings.Replace(valid, `"place"`, `"bogus"`, 1),
			want: "operation must be place or repartition",
		},
		"place rejects in_use": {
			body: strings.Replace(valid, `"profile": "1g"`, `"profile": "1g", "in_use": ["x"]`, 1),
			want: "in_use is only valid for repartition",
		},
		"repartition multiple layouts": {
			body: strings.Replace(strings.Replace(valid, `"place"`, `"repartition"`, 1), `"layouts": [{"gpu": "gpu0", "instances": []}]`, `"layouts": [{"gpu": "gpu0", "instances": []},{"gpu": "gpu1", "instances": []}]`, 1),
			want: "exactly one layout",
		},
		"repartition unknown in_use": {
			body: strings.Replace(strings.Replace(valid, `"place"`, `"repartition"`, 1), `"profile": "1g"`, `"profile": "1g", "in_use": ["nope"]`, 1),
			want: "not in the layout",
		},
		"repartition duplicate in_use": {
			body: `{"operation":"repartition","catalog":{"name":"a","compute_slices":1,"memory_mib":1024,"profiles":[{"name":"1g","slices":1,"memory_mib":1024,"align":1,"max_per_gpu":1}]},"layouts":[{"gpu":"gpu0","instances":[{"id":"x","gpu":"gpu0","profile":"1g","start":0,"state":"ready"}]}],"profile":"1g","in_use":["x","x"]}`,
			want: "duplicate instance id",
		},
		"invalid layout": {
			body: strings.Replace(valid, `"instances": []`, `"instances": [{"id":"i","gpu":"gpu0","profile":"1g","start":0,"state":"bad"}]`, 1),
			want: "invalid state",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run([]string{"-mode", "layout"}, strings.NewReader(tc.body), &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit = %d, want 1; stderr = %q", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"-mode", "bogus"}, strings.NewReader(""), &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "unknown mode") {
		t.Fatalf("bad mode exit=%d stderr=%q", code, stderr.String())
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

func TestRunRejectsOversizedInput(t *testing.T) {
	oversized := strings.Repeat(" ", maxInputBytes+1)
	path := filepath.Join(t.TempDir(), "oversized.json")
	if err := os.WriteFile(path, []byte(oversized), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args  []string
		stdin string
	}{
		"stdin": {stdin: oversized},
		"file":  {args: []string{"-input", path}},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, strings.NewReader(tc.stdin), &stdout, &stderr)
			if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "exceeds") {
				t.Fatalf("oversized exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}
