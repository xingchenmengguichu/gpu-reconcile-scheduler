package provenance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExperimentInventoryCoversDirectories keeps the top-level inventory in
// step with the experiment directories and their READMEs.
func TestExperimentInventoryCoversDirectories(t *testing.T) {
	root := repoRoot(t)
	inventoryBytes, err := os.ReadFile(filepath.Join(root, "experiments", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	inventory := string(inventoryBytes)
	entries, err := os.ReadDir(filepath.Join(root, "experiments"))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "internal" {
			continue
		}
		count++
		name := entry.Name()
		if _, err := os.Stat(filepath.Join(root, "experiments", name, "README.md")); err != nil {
			t.Errorf("experiments/%s is missing README.md: %v", name, err)
		}
		link := "(" + name + "/README.md)"
		if !strings.Contains(inventory, link) {
			t.Errorf("experiments/README.md does not list %s with link %s", name, link)
		}
	}
	if count < 30 {
		t.Fatalf("found only %d experiment directories, inventory test looks wrong", count)
	}
}

// TestExperimentCSVProvenanceClassification requires every checked-in CSV to
// fall into one explicit class: a directory that must carry clean sidecars, or
// a historical directory whose pre-existing missing/dirty sidecars are kept as
// history and never rewritten. A new directory cannot appear unclassified.
func TestExperimentCSVProvenanceClassification(t *testing.T) {
	root := repoRoot(t)

	cleanRequired := map[string]bool{
		"active-contract-model":           true,
		"binding-freshness":               true,
		"contract-closure-matrix":         true,
		"contract-model-v2":               true,
		"contract-model-v3":               true,
		"contract-model-v4":               true,
		"contract-model-v5":               true,
		"contract-model-v6":               true,
		"contract-model-v7":               true,
		"contract-refinement":             true,
		"contract-refinement-v2":          true,
		"contract-refinement-v3":          true,
		"contract-refinement-v4":          true,
		"controller-admission-restart":    true,
		"controller-admission-restart-v2": true,
		"controller-loop":                 true,
		"controller-progress":             true,
		"controller-reset-faults":         true,
		"deadline-queue":                  true,
		"duration-fairness":               true,
		"hold-safe":                       true,
		"integrated-stress":               true,
		"lease-identity":                  true,
		"lifecycle-evidence":              true,
		"provider-profile-cdi":            true,
		"slice-accounting":                true,
		"slice-accounting-e2e":            true,
		"strict-hard-end":                 true,
		"telemetry-queue":                 true,
	}
	historical := map[string]bool{
		"admission-load":       true,
		"admission-restart":    true,
		"comparison-matrix":    true,
		"contract-model":       true,
		"dense-capacity":       true,
		"dense-sensitivity":    true,
		"gap-sweep":            true,
		"gate-sensitivity":     true,
		"k3s-gpu-smoke":        true,
		"ledger-wiring":        true,
		"real-gap-anchor":      true,
		"recovery-comparison":  true,
		"reservation-ablation": true,
		"scale-10k":            true,
		"small-pod-anchor":     true,
		"telemetry-noise":      true,
	}

	csvs, err := filepath.Glob(filepath.Join(root, "experiments", "*", "data", "*.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if len(csvs) < 30 {
		t.Fatalf("found only %d experiment CSVs", len(csvs))
	}
	seen := make(map[string]bool)
	for _, csvPath := range csvs {
		rel, _ := filepath.Rel(root, csvPath)
		dir := filepath.Base(filepath.Dir(filepath.Dir(csvPath)))
		seen[dir] = true
		sidecarPath := csvPath + ".meta.json"
		if cleanRequired[dir] {
			if _, err := os.Stat(sidecarPath); err != nil {
				t.Errorf("%s: required clean sidecar is missing: %v", filepath.ToSlash(rel), err)
				continue
			}
			values := readArtifactSidecarStrict(t, sidecarPath)
			if values["working_tree_state"] != "clean" {
				t.Errorf("%s: working_tree_state = %q, want clean", filepath.ToSlash(rel), values["working_tree_state"])
			}
			continue
		}
		if historical[dir] {
			continue
		}
		t.Errorf("%s: experiment directory %q is not classified in provenance tests", filepath.ToSlash(rel), dir)
	}
	for dir := range cleanRequired {
		if !seen[dir] {
			// New directories may be added in the same change before their frozen
			// artifacts are committed; once present they must satisfy the rule.
			if _, err := os.Stat(filepath.Join(root, "experiments", dir)); err == nil {
				t.Errorf("experiments/%s exists but has no CSV under data/", dir)
			}
		}
	}
}

// TestByteReproInventoryCoversDeterministicExperiments keeps the reproduction
// script aligned with every deterministic experiment directory.
func TestByteReproInventoryCoversDeterministicExperiments(t *testing.T) {
	root := repoRoot(t)
	scriptBytes, err := os.ReadFile(filepath.Join(root, "hack", "verify-evidence-repro.sh"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	dirs := []string{
		"binding-freshness",
		"comparison-matrix",
		"contract-closure-matrix",
		"contract-model",
		"contract-model-v2",
		"contract-model-v3",
		"contract-model-v4",
		"contract-model-v5",
		"contract-model-v6",
		"contract-model-v7",
		"contract-refinement",
		"contract-refinement-v2",
		"contract-refinement-v3",
		"contract-refinement-v4",
		"controller-admission-restart",
		"controller-admission-restart-v2",
		"controller-loop",
		"controller-progress",
		"controller-reset-faults",
		"deadline-queue",
		"dense-capacity",
		"dense-sensitivity",
		"duration-fairness",
		"gap-sweep",
		"gate-sensitivity",
		"hold-safe",
		"integrated-stress",
		"lease-identity",
		"ledger-wiring",
		"lifecycle-evidence",
		"provider-profile-cdi",
		"recovery-comparison",
		"reservation-ablation",
		"scale-10k",
		"slice-accounting",
		"slice-accounting-e2e",
		"strict-hard-end",
		"telemetry-noise",
		"telemetry-queue",
	}
	for _, dir := range dirs {
		if !strings.Contains(script, "experiments/"+dir+"/") {
			t.Errorf("hack/verify-evidence-repro.sh does not regenerate experiments/%s", dir)
		}
	}
}
