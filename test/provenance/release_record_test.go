package provenance

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	releaseImageReferencePattern = regexp.MustCompile(`^([^@]+)@(sha256:[0-9a-f]{64})$`)
	releaseChecksumPattern       = regexp.MustCompile("\\| `checksums\\.txt` SHA-256 \\| `([0-9a-f]{64})` \\|")
	releaseManifestPattern       = regexp.MustCompile("\\| `release-manifest\\.txt` SHA-256 \\| `([0-9a-f]{64})` \\|")
)

type releaseImageRow struct {
	component      string
	activeSupport  string
	archiveRepo    string
	archiveDigest  string
	registryRepo   string
	registryDigest string
}

type activeLoopValueBlock struct {
	repository string
	tag        string
	digest     string
}

// TestReleaseRecordMatchesActiveLoopValues pins the deterministic parts of the
// v0.0.8 release record without network or signature verification: the five
// image rows in docs/operations/releases/v0.0.8.md must match the four
// digest-pinned active-loop image values in
// docs/operations/releases/v0.0.8-active-loop-values.yaml, and the frozen
// compatibility dra-driver digest must stay out of the active-loop values.
// The release asset checksum hashes are also checked for shape because the
// downloaded archives themselves are not checked into the repository.
func TestReleaseRecordMatchesActiveLoopValues(t *testing.T) {
	root := repoRoot(t)
	record := readReleaseFile(t, root, "docs/operations/releases/v0.0.8.md")
	values := readReleaseFile(t, root, "docs/operations/releases/v0.0.8-active-loop-values.yaml")

	for _, want := range []string{
		"| Target version | `0.0.8` |",
		"| Release tag | `v0.0.8` |",
		"[`v0.0.8-active-loop-values.yaml`](v0.0.8-active-loop-values.yaml)",
		"26 checksum entries and 25 manifest entries",
	} {
		if !strings.Contains(record, want) {
			t.Errorf("v0.0.8 release record is missing %q", want)
		}
	}
	if matches := releaseChecksumPattern.FindAllStringSubmatch(record, -1); len(matches) != 1 {
		t.Errorf("v0.0.8 release record has %d checksums.txt SHA-256 rows, want 1", len(matches))
	}
	if matches := releaseManifestPattern.FindAllStringSubmatch(record, -1); len(matches) != 1 {
		t.Errorf("v0.0.8 release record has %d release-manifest.txt SHA-256 rows, want 1", len(matches))
	}

	rows := parseReleaseImageRows(t, record)
	if len(rows) != 5 {
		t.Fatalf("v0.0.8 release record has %d image rows, want 5: %v", len(rows), sortedReleaseComponents(rows))
	}
	for _, component := range []string{
		"extender",
		"lease-controller",
		"lease-gate-controller",
		"collector",
		"dra-driver",
	} {
		if _, present := rows[component]; !present {
			t.Errorf("v0.0.8 release record is missing image row %q", component)
		}
	}
	for component, row := range rows {
		if row.archiveDigest != row.registryDigest {
			t.Errorf("%s archive digest %s differs from registry digest %s", component, row.archiveDigest, row.registryDigest)
		}
		if row.archiveRepo != row.registryRepo {
			t.Errorf("%s archive repository %s differs from registry repository %s", component, row.archiveRepo, row.registryRepo)
		}
		if component == "dra-driver" {
			if !strings.HasPrefix(row.activeSupport, "no") {
				t.Errorf("dra-driver active-loop support = %q, want no", row.activeSupport)
			}
			continue
		}
		if row.activeSupport != "yes" {
			t.Errorf("%s active-loop support = %q, want yes", component, row.activeSupport)
		}
	}

	registry, blocks := parseActiveLoopValueBlocks(t, values)
	if registry != "ghcr.io" {
		t.Errorf("active-loop values registry = %q, want ghcr.io", registry)
	}
	componentForBlock := map[string]string{
		"image":               "extender",
		"leaseController":     "lease-controller",
		"leaseGateController": "lease-gate-controller",
		"collector":           "collector",
	}
	if len(blocks) != len(componentForBlock) {
		t.Errorf("active-loop values has %d blocks, want %d: %v", len(blocks), len(componentForBlock), sortedValueBlocks(blocks))
	}
	for blockName, component := range componentForBlock {
		block, present := blocks[blockName]
		if !present {
			t.Errorf("active-loop values is missing block %q", blockName)
			continue
		}
		row, present := rows[component]
		if !present {
			continue
		}
		if block.digest != row.archiveDigest {
			t.Errorf("%s digest %s does not match v0.0.8 release record digest %s", blockName, block.digest, row.archiveDigest)
		}
		if block.tag != "" {
			t.Errorf("%s tag = %q, want empty digest-only tag", blockName, block.tag)
		}
		if block.repository == "" {
			t.Errorf("%s repository is empty", blockName)
		}
		if blockName == "collector" {
			if block.repository != row.archiveRepo {
				t.Errorf("collector repository = %q, want %q", block.repository, row.archiveRepo)
			}
		} else if want := strings.TrimPrefix(row.archiveRepo, registry+"/"); block.repository != want {
			t.Errorf("%s repository = %q, want %q", blockName, block.repository, want)
		}
	}
	if draDriver, present := rows["dra-driver"]; present {
		if strings.Contains(values, draDriver.archiveDigest) {
			t.Errorf("active-loop values must not include frozen dra-driver digest %s", draDriver.archiveDigest)
		}
	}
	if occurrences := strings.Count(values, "sha256:"); occurrences != len(componentForBlock) {
		t.Errorf("active-loop values has %d digest references, want %d", occurrences, len(componentForBlock))
	}
}

func readReleaseFile(t *testing.T, root, relativePath string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relativePath)))
	if err != nil {
		t.Fatalf("read %s: %v", relativePath, err)
	}
	return string(data)
}

func parseReleaseImageRows(t *testing.T, record string) map[string]releaseImageRow {
	t.Helper()
	rows := make(map[string]releaseImageRow)
	for _, raw := range strings.Split(record, "\n") {
		line := strings.TrimRight(raw, "\r")
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) < 6 {
			continue
		}
		component := strings.Trim(strings.TrimSpace(fields[1]), "`")
		archiveReference := strings.Trim(strings.TrimSpace(fields[3]), "`")
		registryReference := strings.Trim(strings.TrimSpace(fields[4]), "`")
		archiveMatch := releaseImageReferencePattern.FindStringSubmatch(archiveReference)
		if archiveMatch == nil {
			continue
		}
		registryMatch := releaseImageReferencePattern.FindStringSubmatch(registryReference)
		if registryMatch == nil {
			t.Errorf("%s has an invalid registry image reference %q", component, registryReference)
			continue
		}
		if _, duplicate := rows[component]; duplicate {
			t.Errorf("v0.0.8 release record lists component %q more than once", component)
		}
		rows[component] = releaseImageRow{
			component:      component,
			activeSupport:  strings.TrimSpace(fields[2]),
			archiveRepo:    archiveMatch[1],
			archiveDigest:  archiveMatch[2],
			registryRepo:   registryMatch[1],
			registryDigest: registryMatch[2],
		}
	}
	return rows
}

func parseActiveLoopValueBlocks(t *testing.T, values string) (string, map[string]activeLoopValueBlock) {
	t.Helper()
	registry := ""
	blocks := make(map[string]activeLoopValueBlock)
	currentBlock := ""
	for lineNumber, raw := range strings.Split(values, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			key, value, found := strings.Cut(trimmed, ":")
			if !found {
				t.Errorf("active-loop values line %d is not a mapping entry: %q", lineNumber+1, line)
				continue
			}
			key = strings.TrimSpace(key)
			value = strings.Trim(strings.TrimSpace(value), `"'`)
			if key == "registry" {
				registry = value
				continue
			}
			currentBlock = key
			if _, exists := blocks[key]; exists {
				t.Errorf("active-loop values repeats top-level block %q", key)
			}
			blocks[key] = activeLoopValueBlock{}
			continue
		}
		if currentBlock == "" {
			t.Errorf("active-loop values line %d appears before a top-level block", lineNumber+1)
			continue
		}
		field, value, found := strings.Cut(trimmed, ":")
		if !found {
			continue
		}
		field = strings.TrimSpace(field)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		block := blocks[currentBlock]
		switch field {
		case "repository":
			block.repository = value
		case "tag":
			block.tag = value
		case "digest":
			if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(value) {
				t.Errorf("active-loop values %s digest %q is not a sha256 digest", currentBlock, value)
			}
			block.digest = value
		}
		blocks[currentBlock] = block
	}
	return registry, blocks
}

func sortedReleaseComponents(rows map[string]releaseImageRow) []string {
	components := make([]string, 0, len(rows))
	for component := range rows {
		components = append(components, component)
	}
	sort.Strings(components)
	return components
}

func sortedValueBlocks(blocks map[string]activeLoopValueBlock) []string {
	names := make([]string, 0, len(blocks))
	for name := range blocks {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
