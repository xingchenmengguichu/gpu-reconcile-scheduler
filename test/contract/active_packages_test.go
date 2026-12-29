package contract

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// activePackageEntries parses hack/active-packages.txt without hardcoding the
// package list, so a new active package is checked automatically.
func activePackageEntries(t *testing.T, root string) []string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, "hack", "active-packages.txt"))
	if err != nil {
		t.Fatalf("read hack/active-packages.txt: %v", err)
	}
	var entries []string
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		entries = append(entries, trimmed)
	}
	if len(entries) == 0 {
		t.Fatal("hack/active-packages.txt has no package entries")
	}
	return entries
}

// TestActivePackagesListEntriesAreComplete validates every active package
// entry exists, is a directory containing Go files, and is wired into the
// required CI path and active documentation through the list itself.
func TestActivePackagesListEntriesAreComplete(t *testing.T) {
	root := repositoryRoot(t)
	entries := activePackageEntries(t, root)

	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if seen[entry] {
			t.Errorf("hack/active-packages.txt lists %q more than once", entry)
		}
		seen[entry] = true

		if !strings.HasPrefix(entry, "./") {
			t.Errorf("active package %q must start with ./", entry)
			continue
		}
		relative := strings.TrimPrefix(entry, "./")
		if relative == "" || relative == "." || strings.HasPrefix(relative, "../") {
			t.Errorf("active package %q escapes the repository root", entry)
			continue
		}
		if cleaned := "./" + path.Clean(relative); cleaned != entry {
			t.Errorf("active package %q is not a clean path (want %q)", entry, cleaned)
		}

		directory := filepath.Join(root, filepath.FromSlash(relative))
		info, err := os.Stat(directory)
		if err != nil {
			t.Errorf("active package %q does not exist: %v", entry, err)
			continue
		}
		if !info.IsDir() {
			t.Errorf("active package %q is not a directory", entry)
			continue
		}
		items, err := os.ReadDir(directory)
		if err != nil {
			t.Errorf("read active package %q: %v", entry, err)
			continue
		}
		hasGoFile := false
		for _, item := range items {
			if !item.IsDir() && strings.HasSuffix(item.Name(), ".go") {
				hasGoFile = true
				break
			}
		}
		if !hasGoFile {
			t.Errorf("active package %q contains no Go files", entry)
		}
	}

	verifyActive := readFixtureFile(t, "hack/verify-active.sh")
	for _, want := range []string{
		"hack/active-packages.txt",
		`"${packages[@]}"`,
		`"$go_bin" vet "${packages[@]}"`,
		`"$go_bin" test -race "${packages[@]}"`,
	} {
		if !strings.Contains(verifyActive, want) {
			t.Errorf("hack/verify-active.sh does not dynamically use the active package list (%q missing)", want)
		}
	}
	workflow := readFixtureFile(t, ciWorkflowFixture)
	if !strings.Contains(workflow, "bash hack/verify-active.sh") {
		t.Error("ci.yml does not run hack/verify-active.sh for the active package list")
	}

	for _, doc := range []string{
		"docs/scope.md",
		"docs/architecture/formal-contract.md",
		"docs/operations/ci.md",
	} {
		if !strings.Contains(readFixtureFile(t, doc), "hack/active-packages.txt") {
			t.Errorf("%s does not refer to hack/active-packages.txt", doc)
		}
	}
}

func packageListEntries(t *testing.T, root, name string) []string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var entries []string
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		entries = append(entries, trimmed)
	}
	return entries
}

func rootModulePackages(t *testing.T, root string) []string {
	t.Helper()
	var packages []string
	err := filepath.WalkDir(root, func(currentPath string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() || currentPath == root {
			return nil
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "vendor" ||
			name == "testdata" || name == "site" || name == "dist" {
			return filepath.SkipDir
		}
		if _, err := os.Stat(filepath.Join(currentPath, "go.mod")); err == nil {
			return filepath.SkipDir
		}
		items, err := os.ReadDir(currentPath)
		if err != nil {
			return err
		}
		hasGoFile := false
		for _, item := range items {
			if !item.IsDir() && strings.HasSuffix(item.Name(), ".go") {
				hasGoFile = true
				break
			}
		}
		if !hasGoFile {
			return nil
		}
		relative, err := filepath.Rel(root, currentPath)
		if err != nil {
			return err
		}
		packages = append(packages, "./"+filepath.ToSlash(relative))
		return nil
	})
	if err != nil {
		t.Fatalf("walk root module packages: %v", err)
	}
	sort.Strings(packages)
	return packages
}

// TestActivePackageListCoversRootModuleWithExplicitExclusions requires every
// root module package to be either active or named in the explicit exclusion
// list, so a new root package cannot silently skip active verification.
func TestActivePackageListCoversRootModuleWithExplicitExclusions(t *testing.T) {
	root := repositoryRoot(t)
	active := activePackageEntries(t, root)
	excluded := packageListEntries(t, root, "hack/active-packages-excluded.txt")
	discovered := rootModulePackages(t, root)
	if len(discovered) == 0 {
		t.Fatal("root module has no Go packages")
	}
	discoveredSet := make(map[string]bool, len(discovered))
	for _, packagePath := range discovered {
		discoveredSet[packagePath] = true
	}

	activeSet := make(map[string]bool, len(active))
	for _, packagePath := range active {
		if activeSet[packagePath] {
			t.Errorf("hack/active-packages.txt lists %q more than once", packagePath)
		}
		activeSet[packagePath] = true
		if !discoveredSet[packagePath] {
			t.Errorf("hack/active-packages.txt lists %q but it is not a root module package", packagePath)
		}
	}
	excludedSet := make(map[string]bool, len(excluded))
	for _, packagePath := range excluded {
		if excludedSet[packagePath] {
			t.Errorf("hack/active-packages-excluded.txt lists %q more than once", packagePath)
		}
		excludedSet[packagePath] = true
		if activeSet[packagePath] {
			t.Errorf("package %q is listed as both active and excluded", packagePath)
		}
		if !discoveredSet[packagePath] {
			t.Errorf("hack/active-packages-excluded.txt lists %q but it is not a root module package", packagePath)
		}
	}
	for _, packagePath := range discovered {
		if !activeSet[packagePath] && !excludedSet[packagePath] {
			t.Errorf("root module package %q is neither active nor explicitly excluded", packagePath)
		}
	}
	if !activeSet["./pkg/leaseagent"] {
		t.Error("hack/active-packages.txt does not include the active observer package ./pkg/leaseagent")
	}
}
