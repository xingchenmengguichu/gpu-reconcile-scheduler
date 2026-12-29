package contract

import (
	"os"
	"path"
	"path/filepath"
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
