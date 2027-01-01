package provenance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestActiveRunnerArtifactsAreHashPinnedWithoutSidecars keeps the runner-local
// active-loop, active-faults, active-multicard, and active core-library
// experiment outputs tied to their documented digests and to the explicit
// no-sidecar classification. These directories remain verified by their
// package tests and required guards rather than claim-grade or sidecar records.
func TestActiveRunnerArtifactsAreHashPinnedWithoutSidecars(t *testing.T) {
	root := repoRoot(t)
	cases := []struct {
		name    string
		dir     string
		csv     string
		summary string
		docs    []string
	}{
		{
			name:    "active-loop",
			dir:     "experiments/active-loop",
			csv:     "active-loop.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-loop/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-faults",
			dir:     "experiments/active-faults",
			csv:     "active-faults.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-faults/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-lifecycle",
			dir:     "experiments/active-lifecycle",
			csv:     "active-lifecycle.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-lifecycle/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-multicard",
			dir:     "experiments/active-multicard",
			csv:     "active-multicard.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-multicard/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-optimization",
			dir:     "experiments/active-optimization",
			csv:     "active-optimization.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-optimization/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-catalog",
			dir:     "experiments/active-catalog",
			csv:     "active-catalog.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-catalog/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-capacity-ledger",
			dir:     "experiments/active-capacity-ledger",
			csv:     "active-capacity-ledger.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-capacity-ledger/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-regional-plan",
			dir:     "experiments/active-regional-plan",
			csv:     "active-regional-plan.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-regional-plan/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
		{
			name:    "active-role-placement",
			dir:     "experiments/active-role-placement",
			csv:     "active-role-placement.csv",
			summary: "summary.txt",
			docs: []string{
				"experiments/active-role-placement/README.md",
				"experiments/README.md",
				"docs/scope.md",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			directory := filepath.Join(root, filepath.FromSlash(testCase.dir))
			artifacts := []string{testCase.csv, testCase.summary}
			digests := make(map[string]string, len(artifacts))
			for _, artifact := range artifacts {
				path := filepath.Join(directory, artifact)
				digests[artifact] = artifactSidecarSHA256(t, path)
				sidecar := path + ".meta.json"
				if _, err := os.Stat(sidecar); err == nil {
					t.Errorf("%s has unexpected artifactmeta sidecar %s", path, sidecar)
				} else if !os.IsNotExist(err) {
					t.Errorf("stat sidecar %s: %v", sidecar, err)
				}
			}
			for _, doc := range testCase.docs {
				data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(doc)))
				if err != nil {
					t.Fatal(err)
				}
				text := string(data)
				for _, artifact := range artifacts {
					if !strings.Contains(text, digests[artifact]) {
						t.Errorf("%s does not pin %s digest %s", doc, artifact, digests[artifact])
					}
				}
			}
			readme, err := os.ReadFile(filepath.Join(directory, "README.md"))
			if err != nil {
				t.Fatal(err)
			}
			readmeText := string(readme)
			for _, want := range []string{"hash-pinned", "artifactmeta/v1", "not claim-grade"} {
				if !strings.Contains(readmeText, want) {
					t.Errorf("%s does not state %q", testCase.dir, want)
				}
			}
		})
	}
}
