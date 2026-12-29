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
		"experiments/single-node/README.md",
		"experiments/single-node/RESULTS.md",
		"experiments/single-node/platform-limited/README.md",
	} {
		if !strings.Contains(script, snippet) {
			t.Errorf("hack/build-docs.sh does not stage %q", snippet)
		}
	}
}
