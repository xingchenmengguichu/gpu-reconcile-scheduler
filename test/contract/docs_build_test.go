package contract

import (
	"strings"
	"testing"
)

// TestMkDocsStagesLinkedSingleNodeDocs guards the strict MkDocs build against
// links from active documentation into the single-node experiment pages.
func TestMkDocsStagesLinkedSingleNodeDocs(t *testing.T) {
	mkdocs := readFixtureFile(t, "mkdocs.yml")
	if strings.Contains(mkdocs, "\n  experiments/\n") {
		t.Error("mkdocs.yml still excludes experiments from the built documentation")
	}
	for _, path := range []string{
		"experiments/active-loop/README.md",
		"experiments/active-multicard/README.md",
		"experiments/single-node/README.md",
		"experiments/single-node/RESULTS.md",
		"experiments/single-node/platform-limited/README.md",
	} {
		if !strings.Contains(mkdocs, "\n  "+path+"\n") {
			t.Errorf("mkdocs.yml not_in_nav is missing %q", path)
		}
	}

	script := readFixtureFile(t, "hack/build-docs.sh")
	for _, snippet := range []string{
		"experiments/active-loop/README.md",
		"experiments/active-multicard/README.md",
		"experiments/single-node/README.md",
		"experiments/single-node/RESULTS.md",
		"experiments/single-node/platform-limited/README.md",
	} {
		if !strings.Contains(script, snippet) {
			t.Errorf("hack/build-docs.sh does not stage %q", snippet)
		}
	}
}

// TestActiveDocsCheckCoversClosedLoopADRAndArtifacts guards the required
// documentation check so the closed-loop ADR 0028, the active-loop READMEs,
// and the checked-in active-loop CSV/summary artifacts cannot drop out of the
// required guards job.
func TestActiveDocsCheckCoversClosedLoopADRAndArtifacts(t *testing.T) {
	script := readFixtureFile(t, "hack/verify-active-docs.sh")
	for _, snippet := range []string{
		"docs/adr/0028-closed-loop-evidence-and-recovery.md",
		"experiments/active-loop/README.md",
		"test/e2e/active-loop/README.md",
		"experiments/active-loop/active-loop.csv",
		"experiments/active-loop/summary.txt",
		"csv_sha256",
		"evidence_class=synthetic_functional",
		"claim_grade=false",
		"criteria=pass",
	} {
		if !strings.Contains(script, snippet) {
			t.Errorf("hack/verify-active-docs.sh is missing %q", snippet)
		}
	}
	workflow := readFixtureFile(t, ciWorkflowFixture)
	guards := yamlBlockAtHeading(t, workflow, "  guards:")
	if !strings.Contains(guards, "bash hack/verify-active-docs.sh") {
		t.Error("ci guards job does not run hack/verify-active-docs.sh")
	}
	if !strings.Contains(guards, "bash hack/build-docs.sh --strict") {
		t.Error("ci guards job does not run the strict MkDocs build")
	}
}
