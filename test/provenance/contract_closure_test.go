package provenance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	obligationRowRe = regexp.MustCompile(`^\|\s*(O[1-5]\.\d+)\s*\|`)
	pathTokenRe     = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])((?:pkg|plugins|experiments|evidence|docs|hack)/[A-Za-z0-9_./*-]+)`)
)

var obligationIDs = []string{
	"O1.1", "O1.2", "O1.3", "O1.4", "O1.5", "O1.6", "O1.7",
	"O2.1", "O2.2", "O2.3", "O2.4", "O2.5",
	"O3.1", "O3.2", "O3.3", "O3.4", "O3.5", "O3.6",
	"O4.1", "O4.2", "O4.3",
	"O5.1", "O5.2", "O5.3",
}

var closureExperiments = []string{
	"contract-model-v5",
	"contract-model-v6",
	"contract-model-v7",
	"contract-refinement-v2",
	"contract-refinement-v4",
	"contract-closure-matrix",
}

// TestProofObligationsCoverClosureArtifacts keeps the proof-obligation ledger
// aligned with the closure evidence and the ADR that introduced it. It checks
// that every obligation row exists and cites at least one real repository
// path; it is a drift guard, not a proof checker.
func TestProofObligationsCoverClosureArtifacts(t *testing.T) {
	root := repoRoot(t)
	ledgerPath := filepath.Join(root, "docs/architecture/proof-obligations.md")
	body, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatalf("read proof obligations: %v", err)
	}
	ledger := string(body)

	rows := make(map[string]string, len(obligationIDs))
	for _, line := range strings.Split(ledger, "\n") {
		match := obligationRowRe.FindStringSubmatch(line)
		if len(match) == 2 {
			rows[match[1]] = line
		}
	}
	for _, id := range obligationIDs {
		row, ok := rows[id]
		if !ok {
			t.Errorf("docs/architecture/proof-obligations.md is missing obligation row %s", id)
			continue
		}
		if !rowReferencesExistingPath(root, row) {
			t.Errorf("obligation %s cites no existing pkg/experiments/evidence/docs path: %s", id, row)
		}
	}

	for _, needle := range []string{
		"contract-model-v5",
		"contract-model-v6",
		"contract-model-v7",
		"contract-refinement-v2",
		"contract-refinement-v4",
		"contract-closure-matrix",
		"0024-contract-closure-v5-and-full-chain-evidence.md",
		"contribution-and-closure.md",
	} {
		if !strings.Contains(ledger, needle) {
			t.Errorf("docs/architecture/proof-obligations.md does not reference %q", needle)
		}
	}
}

// TestContractClosureEvidenceArtifactsExist checks that the new evidence pages,
// documentation, and frozen experiment artifacts required by the closure round
// are present and linked from the indexes.
func TestContractClosureEvidenceArtifactsExist(t *testing.T) {
	root := repoRoot(t)
	for _, rel := range []string{
		"docs/adr/0024-contract-closure-v5-and-full-chain-evidence.md",
		"docs/adr/0025-closure-alignment-activation-clock-reset-identity-and-two-phase-flow.md",
		"docs/adr/0026-delete-uid-preconditions-and-reset-fault-matrix.md",
		"docs/architecture/contribution-and-closure.md",
		"evidence/contract-model-v5.md",
		"evidence/contract-model-v6.md",
		"evidence/contract-model-v7.md",
		"evidence/controller-reset-faults.md",
		"evidence/contract-refinement-v2.md",
		"evidence/contract-refinement-v4.md",
		"evidence/contract-closure-matrix.md",
		"evidence/controller-admission-restart-v2.md",
		"evidence/two-phase-local-flow.md",
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("required closure document %s is missing: %v", rel, err)
		}
	}

	evidenceIndex, err := os.ReadFile(filepath.Join(root, "evidence", "README.md"))
	if err != nil {
		t.Fatalf("read evidence/README.md: %v", err)
	}
	experimentIndex, err := os.ReadFile(filepath.Join(root, "experiments", "README.md"))
	if err != nil {
		t.Fatalf("read experiments/README.md: %v", err)
	}
	reproScript, err := os.ReadFile(filepath.Join(root, "hack", "verify-evidence-repro.sh"))
	if err != nil {
		t.Fatalf("read hack/verify-evidence-repro.sh: %v", err)
	}

	for _, name := range closureExperiments {
		for _, rel := range []string{
			"experiments/" + name + "/README.md",
			"experiments/" + name + "/frozen_test.go",
			"experiments/" + name + "/data/" + name + ".csv",
			"experiments/" + name + "/data/" + name + "-repeat.csv",
			"experiments/" + name + "/data/" + name + ".csv.meta.json",
			"experiments/" + name + "/data/" + name + "-repeat.csv.meta.json",
		} {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
				t.Errorf("closure experiment artifact %s is missing: %v", rel, err)
			}
		}
		if !strings.Contains(string(evidenceIndex), "("+name+".md)") {
			t.Errorf("evidence/README.md does not link evidence/%s.md", name)
		}
		if !strings.Contains(string(experimentIndex), "("+name+"/README.md)") {
			t.Errorf("experiments/README.md does not link experiments/%s/README.md", name)
		}
		if !strings.Contains(string(reproScript), "experiments/"+name+"/") {
			t.Errorf("hack/verify-evidence-repro.sh does not reproduce experiments/%s", name)
		}
	}

	for _, rel := range []string{
		"experiments/controller-admission-restart-v2/README.md",
		"experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv",
		"experiments/controller-admission-restart-v2/data/controller-admission-restart-v2-repeat.csv",
		"experiments/controller-admission-restart-v2/data/controller-admission-restart-v2.csv.meta.json",
		"experiments/controller-admission-restart-v2/data/controller-admission-restart-v2-repeat.csv.meta.json",
		"plugins/kube-scheduler/cmd/reservation-controller/controller_admission_restart_v2_frozen_test.go",
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("closure experiment artifact %s is missing: %v", rel, err)
		}
	}
	if !strings.Contains(string(evidenceIndex), "(controller-admission-restart-v2.md)") {
		t.Error("evidence/README.md does not link evidence/controller-admission-restart-v2.md")
	}
	if !strings.Contains(string(evidenceIndex), "(two-phase-local-flow.md)") {
		t.Error("evidence/README.md does not link evidence/two-phase-local-flow.md")
	}
	if !strings.Contains(string(experimentIndex), "(controller-admission-restart-v2/README.md)") {
		t.Error("experiments/README.md does not link experiments/controller-admission-restart-v2/README.md")
	}
	if !strings.Contains(string(reproScript), "experiments/controller-admission-restart-v2/") {
		t.Error("hack/verify-evidence-repro.sh does not reproduce experiments/controller-admission-restart-v2")
	}

	for _, rel := range []string{
		"experiments/controller-reset-faults/README.md",
		"experiments/controller-reset-faults/data/controller-reset-faults.csv",
		"experiments/controller-reset-faults/data/controller-reset-faults-repeat.csv",
		"experiments/controller-reset-faults/data/controller-reset-faults.csv.meta.json",
		"experiments/controller-reset-faults/data/controller-reset-faults-repeat.csv.meta.json",
		"plugins/kube-scheduler/cmd/reservation-controller/controller_reset_fault_matrix_test.go",
		"plugins/kube-scheduler/cmd/reservation-controller/controller_reset_fault_matrix_frozen_test.go",
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("closure experiment artifact %s is missing: %v", rel, err)
		}
	}
	if !strings.Contains(string(evidenceIndex), "(controller-reset-faults.md)") {
		t.Error("evidence/README.md does not link evidence/controller-reset-faults.md")
	}
	if !strings.Contains(string(experimentIndex), "(controller-reset-faults/README.md)") {
		t.Error("experiments/README.md does not link experiments/controller-reset-faults/README.md")
	}
	if !strings.Contains(string(reproScript), "experiments/controller-reset-faults/") {
		t.Error("hack/verify-evidence-repro.sh does not reproduce experiments/controller-reset-faults")
	}
}

func rowReferencesExistingPath(root, row string) bool {
	for _, match := range pathTokenRe.FindAllStringSubmatch(row, -1) {
		if len(match) != 2 {
			continue
		}
		if tokenExists(root, match[1]) {
			return true
		}
	}
	return false
}

func tokenExists(root, token string) bool {
	token = strings.TrimRight(token, ".,;:)`")
	if token == "" {
		return false
	}
	if strings.ContainsAny(token, "*?[") {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(token)))
		return err == nil && len(matches) > 0
	}
	if strings.Contains(filepath.Base(token), ".") {
		switch filepath.Ext(token) {
		case ".go", ".md", ".sh", ".json", ".csv", ".yaml", ".yml", ".txt", ".py", ".tex":
		default:
			// Dotted identifiers such as pkg/lease.EffectiveCard are not paths.
			return false
		}
	}
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(token)))
	return err == nil
}
