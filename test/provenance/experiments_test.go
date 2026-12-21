package provenance

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestExperimentReadmesAreCurrent prevents experiment READMEs from keeping
// pre-registration placeholders after their runner and data have landed.
func TestExperimentReadmesAreCurrent(t *testing.T) {
	root := repoRoot(t)
	readmes, err := filepath.Glob(filepath.Join(root, "experiments", "*", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(readmes) < 10 {
		t.Fatalf("found %d experiment READMEs, want at least 10", len(readmes))
	}
	stale := []string{
		"data: none yet",
		"runner does not exist yet",
		"data files do not",
		"not available until the runner lands",
		"land in later commits",
		"are a later commit",
	}
	for _, path := range readmes {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ToLower(string(data))
		rel, _ := filepath.Rel(root, path)
		for _, phrase := range stale {
			if strings.Contains(text, phrase) {
				t.Errorf("%s: still contains stale phrase %q", rel, phrase)
			}
		}
	}
}

// TestExperimentCommandsAndOutputPathsExist checks that every documented
// experiment command targets an existing package, every documented -out /
// -summary / -latency-out path exists, and the runner source defines the flag.
func TestExperimentCommandsAndOutputPathsExist(t *testing.T) {
	root := repoRoot(t)
	readmes, err := filepath.Glob(filepath.Join(root, "experiments", "*", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	runRe := regexp.MustCompile(`go run\s+\./(experiments/[A-Za-z0-9_./-]+)`)
	flagRe := regexp.MustCompile(`(?:^|\s)-(?:latency-out|summary|out|runs-out|reclaim-out|weight-out)\s+([^\s\\` + "`" + `]+)`)
	testRunRe := regexp.MustCompile(`go test\b[^\n]*?-run\s+(?:'([^']+)'|"([^"]+)"|(\S+))`)
	names := testNames(t, root)

	for _, path := range readmes {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		rel, _ := filepath.Rel(root, path)
		experimentDir := filepath.Base(filepath.Dir(path))

		for _, match := range runRe.FindAllStringSubmatch(text, -1) {
			target := filepath.Join(root, filepath.FromSlash(match[1]))
			info, err := os.Stat(target)
			if err != nil || !info.IsDir() {
				t.Errorf("%s: go run path %q does not exist as a directory", rel, match[1])
			}
		}
		flagMatches := flagRe.FindAllStringSubmatch(text, -1)
		var mainSource []byte
		if len(flagMatches) > 0 {
			mainSource, err = os.ReadFile(filepath.Join(root, "experiments", experimentDir, "main.go"))
			if err != nil {
				t.Errorf("%s: runner main.go missing: %v", rel, err)
			}
		}
		for _, match := range flagMatches {
			field := strings.Fields(strings.TrimSpace(match[0]))
			if len(field) == 0 {
				continue
			}
			flag := strings.TrimPrefix(field[0], "-")
			if len(mainSource) > 0 && !strings.Contains(string(mainSource), `"`+flag+`"`) {
				t.Errorf("%s: documented flag -%s is not defined in experiments/%s/main.go", rel, flag, experimentDir)
			}
			target := filepath.Join(root, filepath.FromSlash(match[1]))
			info, err := os.Stat(target)
			if err != nil || info.IsDir() {
				t.Errorf("%s: documented output path %q does not exist as a file", rel, match[1])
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

	// Evidence pages also document -out/-summary paths; scan all public
	// markdown so a page cannot point at a missing data file.
	files := append(markdownFiles(t, root), readmes...)
	sort.Strings(files)
	seen := make(map[string]bool, len(files))
	for _, path := range files {
		if seen[path] {
			continue
		}
		seen[path] = true
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		for _, match := range flagRe.FindAllStringSubmatch(string(data), -1) {
			target := filepath.Join(root, filepath.FromSlash(match[1]))
			info, err := os.Stat(target)
			if err != nil || info.IsDir() {
				t.Errorf("%s: documented output path %q does not exist as a file", rel, match[1])
			}
		}
	}
}
