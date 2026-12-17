// Package provenance checks that public claims and the commands that reproduce
// them stay connected. It is a test, not a prose linter: every failure names a
// file and the missing or dangling element.
package provenance

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scenarios"
)

var (
	runCommandRe  = regexp.MustCompile(`go run\s+\./((?:cmd|experiments)/[A-Za-z0-9_./-]+)`)
	pythonRunRe   = regexp.MustCompile(`python3?\s+([A-Za-z0-9_./-]+\.py)`)
	testRunRe     = regexp.MustCompile(`go test\b[^\n]*?-run\s+(?:'([^']+)'|"([^"]+)"|(\S+))`)
	scenarioRe    = regexp.MustCompile(`scenario=([a-z0-9-]+)`)
	drivePathRe   = regexp.MustCompile(`(?:^|[\s` + "`" + `(])([A-Za-z]):[\\/]`)
	unixLocalRe   = regexp.MustCompile(`(?:^|[\s` + "`" + `(])/[cd]/`)
	forbiddenPath = []string{".local/", "thesis/", "_artifacts/"}
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func markdownFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	for _, dir := range []string{"docs", "evidence", "skills"} {
		base := filepath.Join(root, dir)
		err := filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == ".git" || entry.Name() == ".site" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".md") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
	for _, name := range []string{"README.md", "README.zh-CN.md"} {
		files = append(files, filepath.Join(root, name))
	}
	return files
}

func testNames(t *testing.T, root string) map[string]bool {
	t.Helper()
	names := make(map[string]bool)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if name == ".git" || name == ".site" || name == "dist" || name == "bin" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && strings.HasPrefix(fn.Name.Name, "Test") {
				names[fn.Name.Name] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk test files: %v", err)
	}
	return names
}

func expectedScenarios(t *testing.T, root string) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "hack", "expected-demo.txt"))
	if err != nil {
		t.Fatal(err)
	}
	known := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		if match := scenarioRe.FindStringSubmatch(line); match != nil {
			known[match[1]] = true
		}
	}
	for _, name := range scenarios.Names() {
		known[name] = true
	}
	return known
}

func checkReproduce(t *testing.T, path, text string) {
	t.Helper()
	rel, _ := filepath.Rel(repoRoot(t), path)
	hasResult := strings.Contains(text, "## Result")
	hasReproduce := strings.Contains(text, "## Reproduce")
	if !hasResult {
		t.Errorf("%s: missing ## Result", rel)
	}
	if !hasReproduce {
		t.Errorf("%s: missing ## Reproduce", rel)
		return
	}
	if !hasResult {
		return
	}
	block := section(text, "## Reproduce")
	if strings.TrimSpace(block) == "" {
		t.Errorf("%s: ## Reproduce is empty", rel)
		return
	}
	if !strings.Contains(block, "make demo") && !strings.Contains(block, "go run") && !strings.Contains(block, "go test") {
		t.Errorf("%s: ## Reproduce has no runnable command", rel)
	}
}

func section(text, heading string) string {
	start := strings.Index(text, heading)
	if start < 0 {
		return ""
	}
	rest := text[start+len(heading):]
	if next := strings.Index(rest, "\n## "); next >= 0 {
		return rest[:next]
	}
	return rest
}

func TestEvidencePagesHaveReproduce(t *testing.T) {
	root := repoRoot(t)
	for _, path := range markdownFiles(t, root) {
		if !strings.Contains(filepath.ToSlash(path), "/evidence/") || filepath.Base(path) == "README.md" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		checkReproduce(t, path, string(data))
	}
}

// comparisonEvidence lists the pages that compare a baseline path with the
// path under test. Each one must state the baseline explicitly, including the
// retry or wait policy when the result depends on it.
var comparisonEvidence = []string{
	"evidence/reconcile-gate.md",
	"evidence/interference-placement.md",
	"evidence/idle-reclaim.md",
	"evidence/governance-ledger.md",
	"evidence/dense-packing.md",
	"evidence/dense-sensitivity.md",
	"evidence/dense-capacity.md",
	"evidence/collector-push.md",
	"evidence/telemetry-noise.md",
	"evidence/comparison-matrix.md",
	"evidence/scale-10k.md",
	"evidence/ledger-wiring.md",
}

func TestComparisonEvidenceHasBaseline(t *testing.T) {
	root := repoRoot(t)
	for _, rel := range comparisonEvidence {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if strings.TrimSpace(section(string(data), "## Baseline")) == "" {
			t.Errorf("%s: comparison page has no ## Baseline section", rel)
		}
	}
}

func TestDocumentCommandsExist(t *testing.T) {
	root := repoRoot(t)
	names := testNames(t, root)
	for _, path := range markdownFiles(t, root) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		rel, _ := filepath.Rel(root, path)
		for _, match := range runCommandRe.FindAllStringSubmatch(text, -1) {
			if _, err := os.Stat(filepath.Join(root, match[1])); err != nil {
				t.Errorf("%s: go run path %q does not exist", rel, match[1])
			}
		}
		for _, match := range pythonRunRe.FindAllStringSubmatch(text, -1) {
			if strings.HasPrefix(match[1], "experiments/") {
				if _, err := os.Stat(filepath.Join(root, match[1])); err != nil {
					t.Errorf("%s: python script %q does not exist", rel, match[1])
				}
			}
		}
		for _, match := range testRunRe.FindAllStringSubmatch(text, -1) {
			token := match[1] + match[2] + match[3]
			for _, part := range strings.Split(token, "|") {
				name := strings.Trim(part, "^$'\" ")
				if strings.HasPrefix(name, "Test") && !names[name] {
					t.Errorf("%s: go test -run %q has no matching test", rel, name)
				}
			}
		}
	}
}

func TestDocumentPathsArePortable(t *testing.T) {
	for _, path := range markdownFiles(t, repoRoot(t)) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		rel, _ := filepath.Rel(repoRoot(t), path)
		if filepath.ToSlash(rel) == "docs/architecture/repository-layout.md" {
			// This page documents which paths are local-only; naming them is
			// the point of the page.
			continue
		}
		for _, marker := range forbiddenPath {
			if strings.Contains(text, marker) {
				t.Errorf("%s: references local-only path %q", rel, marker)
			}
		}
		if match := drivePathRe.FindStringSubmatch(text); match != nil {
			t.Errorf("%s: references a Windows drive path %q", rel, match[0])
		}
		if match := unixLocalRe.FindStringSubmatch(text); match != nil {
			t.Errorf("%s: references a local Unix path %q", rel, match[0])
		}
	}
}

// TestEvidenceScenarioLinesArePinned requires every printed scenario line in
// an evidence page to match hack/expected-demo.txt verbatim. A page cannot
// keep an old number that the simulator no longer prints.
func TestEvidenceScenarioLinesArePinned(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "hack", "expected-demo.txt"))
	if err != nil {
		t.Fatal(err)
	}
	expected := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "scenario=") {
			expected[line] = true
		}
	}
	for _, path := range markdownFiles(t, root) {
		if !strings.Contains(filepath.ToSlash(path), "/evidence/") || filepath.Base(path) == "README.md" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "scenario=") && !expected[line] {
				t.Errorf("%s: scenario line is not in hack/expected-demo.txt: %q", rel, line)
			}
		}
	}
}

func TestEvidenceScenariosArePinned(t *testing.T) {
	root := repoRoot(t)
	known := expectedScenarios(t, root)
	evidenceDir := filepath.Join(root, "evidence")
	err := filepath.WalkDir(evidenceDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, _ := filepath.Rel(root, path)
		for _, match := range scenarioRe.FindAllStringSubmatch(string(data), -1) {
			if !known[match[1]] {
				t.Errorf("%s: scenario %q is not in hack/expected-demo.txt or pkg/scenarios", rel, match[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
