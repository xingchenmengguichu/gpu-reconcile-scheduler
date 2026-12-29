package contract

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type fuzzTargetEntry struct {
	packagePath string
	name        string
}

func activeFuzzTargetEntries(t *testing.T, root string) []fuzzTargetEntry {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, "hack", "fuzz-targets.txt"))
	if err != nil {
		t.Fatalf("read hack/fuzz-targets.txt: %v", err)
	}
	var entries []fuzzTargetEntry
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) != 2 {
			t.Fatalf("malformed hack/fuzz-targets.txt line %q: want two fields", line)
		}
		if !strings.HasPrefix(fields[0], "./") {
			t.Fatalf("fuzz target package %q must start with ./", fields[0])
		}
		if !strings.HasPrefix(fields[1], "Fuzz") {
			t.Fatalf("fuzz target name %q must start with Fuzz", fields[1])
		}
		entries = append(entries, fuzzTargetEntry{packagePath: fields[0], name: fields[1]})
	}
	if len(entries) == 0 {
		t.Fatal("hack/fuzz-targets.txt has no fuzz targets")
	}
	return entries
}

var fuzzFunctionPattern = regexp.MustCompile(`(?m)^func (Fuzz[A-Za-z0-9_]*)\(f \*testing\.F\)`)

func discoveredFuzzTargets(t *testing.T, root string) map[string]bool {
	t.Helper()
	found := make(map[string]bool)
	for _, packagePath := range activePackageEntries(t, root) {
		directory := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(packagePath, "./")))
		items, err := os.ReadDir(directory)
		if err != nil {
			t.Fatalf("read active package %s: %v", packagePath, err)
		}
		for _, item := range items {
			if item.IsDir() || !strings.HasSuffix(item.Name(), "_test.go") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(directory, item.Name()))
			if err != nil {
				t.Fatalf("read %s/%s: %v", packagePath, item.Name(), err)
			}
			for _, match := range fuzzFunctionPattern.FindAllStringSubmatch(string(data), -1) {
				found[packagePath+" "+match[1]] = true
			}
		}
	}
	return found
}

func TestActiveFuzzTargetsListMatchesActivePackages(t *testing.T) {
	root := repositoryRoot(t)
	entries := activeFuzzTargetEntries(t, root)
	listed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		key := entry.packagePath + " " + entry.name
		if listed[key] {
			t.Errorf("hack/fuzz-targets.txt lists %q more than once", key)
		}
		listed[key] = true
		corpusDirectory := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(entry.packagePath, "./")),
			"testdata", "fuzz", entry.name)
		items, err := os.ReadDir(corpusDirectory)
		if err != nil {
			t.Errorf("fuzz target %s has no checked-in corpus directory %s: %v", key, corpusDirectory, err)
			continue
		}
		hasSeed := false
		for _, item := range items {
			if !item.IsDir() {
				hasSeed = true
				break
			}
		}
		if !hasSeed {
			t.Errorf("fuzz target %s has an empty checked-in corpus directory", key)
		}
	}
	discovered := discoveredFuzzTargets(t, root)
	for key := range discovered {
		if !listed[key] {
			t.Errorf("active fuzz target %q is missing from hack/fuzz-targets.txt", key)
		}
	}
	for key := range listed {
		if !discovered[key] {
			t.Errorf("hack/fuzz-targets.txt lists %q but no active Fuzz test was found", key)
		}
	}
}

func TestFuzzSmokeScriptAndRequiredWorkflow(t *testing.T) {
	script := readFixtureFile(t, "hack/verify-fuzz.sh")
	for _, want := range []string{
		"hack/fuzz-targets.txt",
		`-run '^$'`,
		`-fuzz="^${target}$"`,
		`-fuzztime="$fuzz_time"`,
		"FUZZTIME",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("hack/verify-fuzz.sh is missing %q", want)
		}
	}
	workflow := readFixtureFile(t, ciWorkflowFixture)
	build := yamlBlockAtHeading(t, workflow, "  build:")
	for _, want := range []string{
		"name: fuzz smoke",
		`FUZZTIME: "3s"`,
		"bash hack/verify-fuzz.sh",
	} {
		if !strings.Contains(build, want) {
			t.Errorf("ci build job fuzz smoke is missing %q", want)
		}
	}
	if strings.Contains(build, "-fuzz=FuzzExtenderPod") {
		t.Error("ci build job still runs only the single extender fuzz target")
	}
	makefile := readFixtureFile(t, makefileFixture)
	fuzzTarget := makeTargetBlock(t, makefile, "fuzz-smoke")
	if !strings.Contains(fuzzTarget, "bash hack/verify-fuzz.sh") {
		t.Error("Makefile fuzz-smoke target does not run hack/verify-fuzz.sh")
	}
	verifyActive := makeTargetBlock(t, makefile, "verify-active")
	if !strings.Contains(verifyActive, "bash hack/verify-fuzz.sh") {
		t.Error("Makefile verify-active target does not run hack/verify-fuzz.sh")
	}
}

func TestFuzzNightlyWorkflowIsScheduledAndPinned(t *testing.T) {
	workflow := readFixtureFile(t, ".github/workflows/fuzz-nightly.yml")
	for _, want := range []string{
		"schedule:",
		"cron:",
		"workflow_dispatch:",
		"bash hack/verify-fuzz.sh",
		`FUZZTIME: "60s"`,
		"if: always()",
		"actions/upload-artifact@",
		"fuzz-nightly.log",
		"pkg/**/testdata/fuzz/**",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("fuzz-nightly.yml is missing %q", want)
		}
	}
	if strings.Contains(workflow, "continue-on-error") {
		t.Error("fuzz-nightly.yml must not allow fuzz failures to pass")
	}
	usesPattern := regexp.MustCompile(`(?m)^[ \t]*-?[ \t]*uses:[ \t]*(\S+)`)
	references := usesPattern.FindAllStringSubmatch(workflow, -1)
	if len(references) == 0 {
		t.Fatal("fuzz-nightly.yml has no action references")
	}
	for _, match := range references {
		reference := match[1]
		action, sha, found := strings.Cut(reference, "@")
		if !found || action == "" || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) {
			t.Errorf("fuzz-nightly.yml action reference is not pinned to a 40-character commit SHA: %s", reference)
		}
	}
}
