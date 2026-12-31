package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	backtickTokenPattern = regexp.MustCompile("`([^`]+)`")
	digestPairPattern    = regexp.MustCompile(`([A-Za-z0-9_./-]+)=([0-9a-f]{64})`)
	sha256HexPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type scopeEvidenceRow struct {
	claimClass string
	artifact   string
	command    string
	digest     string
	owner      string
}

func parseScopeEvidenceMatrix(t *testing.T, scope string) []scopeEvidenceRow {
	t.Helper()
	start := strings.Index(scope, "## Evidence boundary")
	if start < 0 {
		t.Fatal("docs/scope.md has no Evidence boundary section")
	}
	section := scope[start:]
	if next := strings.Index(section[len("## Evidence boundary"):], "\n## "); next >= 0 {
		section = section[:len("## Evidence boundary")+next]
	}
	lines := strings.Split(strings.ReplaceAll(section, "\r\n", "\n"), "\n")
	headerIndex := -1
	var headers []string
	for index, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "| Evidence class |") {
			continue
		}
		headerIndex = index
		for _, cell := range strings.Split(strings.Trim(line, "|"), "|") {
			headers = append(headers, strings.TrimSpace(cell))
		}
		break
	}
	if headerIndex < 0 {
		t.Fatal("docs/scope.md evidence matrix header is missing")
	}
	requiredColumns := map[string]int{}
	for index, header := range headers {
		requiredColumns[header] = index
	}
	for _, want := range []string{"Artifact", "Command", "Digest", "Owner", "Claim class"} {
		if _, ok := requiredColumns[want]; !ok {
			t.Errorf("docs/scope.md evidence matrix is missing column %q", want)
		}
	}
	var rows []scopeEvidenceRow
	for _, line := range lines[headerIndex+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			break
		}
		if !strings.HasPrefix(trimmed, "|") {
			break
		}
		cells := strings.Split(strings.Trim(trimmed, "|"), "|")
		if len(cells) != len(headers) {
			t.Fatalf("evidence matrix row has %d cells, want %d: %s", len(cells), len(headers), trimmed)
		}
		for index := range cells {
			cells[index] = strings.TrimSpace(cells[index])
		}
		if strings.Trim(cells[0], "-: ") == "" {
			continue
		}
		row := scopeEvidenceRow{
			artifact:   cells[requiredColumns["Artifact"]],
			command:    cells[requiredColumns["Command"]],
			digest:     cells[requiredColumns["Digest"]],
			owner:      cells[requiredColumns["Owner"]],
			claimClass: cells[requiredColumns["Claim class"]],
		}
		if row.artifact == "" || row.command == "" || row.digest == "" || row.owner == "" || row.claimClass == "" {
			t.Errorf("evidence matrix row %q has an empty required field", cells[0])
		}
		rows = append(rows, row)
	}
	if len(rows) < 5 {
		t.Fatalf("evidence matrix has %d rows, want at least 5 evidence classes", len(rows))
	}
	return rows
}

func scopeArtifactPaths(t *testing.T, cell string) []string {
	t.Helper()
	var paths []string
	for _, match := range backtickTokenPattern.FindAllStringSubmatch(cell, -1) {
		token := strings.TrimSpace(match[1])
		if token == "" || strings.HasPrefix(token, "<") || strings.Contains(token, "://") {
			continue
		}
		if !strings.Contains(token, "/") {
			continue
		}
		paths = append(paths, token)
	}
	return paths
}

func verifyScopeCommand(t *testing.T, root, command string) {
	t.Helper()
	command = strings.TrimSpace(command)
	if command == "" {
		return
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return
	}
	switch fields[0] {
	case "bash", "python3", "python":
		script := ""
		for _, field := range fields[1:] {
			if strings.HasPrefix(field, "-") {
				continue
			}
			script = field
			break
		}
		if script == "" || strings.HasPrefix(script, "<") {
			t.Errorf("command %q does not name a script", command)
			return
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(script))); err != nil {
			t.Errorf("command %q references missing script %s", command, script)
		}
	case "go":
		if len(fields) < 3 || (fields[1] != "test" && fields[1] != "run") {
			t.Errorf("unsupported go command %q", command)
			return
		}
		target := ""
		for _, field := range fields[2:] {
			if strings.HasPrefix(field, "./") {
				target = field
				break
			}
		}
		if target == "" {
			t.Errorf("command %q does not name a package", command)
			return
		}
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(target, "./"))))
		if err != nil || !info.IsDir() {
			t.Errorf("command %q references missing package %s", command, target)
		}
	case "make":
		if len(fields) < 2 {
			t.Errorf("command %q does not name a Make target", command)
			return
		}
		makefile, err := os.ReadFile(filepath.Join(root, "Makefile"))
		if err != nil {
			t.Fatalf("read Makefile: %v", err)
		}
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(fields[1]) + `:`).Match(makefile) {
			t.Errorf("command %q references missing Make target %q", command, fields[1])
		}
	default:
		t.Errorf("unsupported evidence command %q", command)
	}
}

func TestScopeEvidenceMatrixReferencesExist(t *testing.T) {
	root := repositoryRoot(t)
	scope := readFixtureFile(t, "docs/scope.md")
	rows := parseScopeEvidenceMatrix(t, scope)

	for _, row := range rows {
		artifacts := scopeArtifactPaths(t, row.artifact)
		for _, artifact := range artifacts {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(artifact))); err != nil {
				t.Errorf("evidence matrix artifact %q does not exist", artifact)
			}
		}

		for _, match := range backtickTokenPattern.FindAllStringSubmatch(row.command, -1) {
			for _, command := range strings.Split(match[1], ";") {
				verifyScopeCommand(t, root, command)
			}
		}

		digests := digestPairPattern.FindAllStringSubmatch(row.digest, -1)
		allHex := sha256HexPattern.FindAllString(row.digest, -1)
		if len(digests) == 0 && len(allHex) > 0 {
			t.Errorf("evidence matrix digest %q must pair a file name with its SHA-256", row.digest)
		}
		if len(digests) == 0 {
			lowered := strings.ToLower(row.digest)
			if !strings.Contains(lowered, "not pinned") && !strings.Contains(lowered, "unrun") && !strings.Contains(lowered, "none") {
				t.Errorf("evidence matrix digest %q is neither a verified digest nor explicitly unrun/unpinned", row.digest)
			}
			continue
		}
		for _, match := range digests {
			name, expected := match[1], match[2]
			var target string
			for _, artifact := range artifacts {
				if artifact == name || filepath.Base(artifact) == name {
					if target != "" {
						t.Fatalf("digest reference %q is ambiguous", name)
					}
					target = artifact
				}
			}
			if target == "" {
				t.Errorf("evidence matrix digest %q names no artifact in the same row", name)
				continue
			}
			body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(target)))
			if err != nil {
				t.Errorf("read evidence digest artifact %s: %v", target, err)
				continue
			}
			sum := sha256.Sum256(body)
			actual := hex.EncodeToString(sum[:])
			if actual != expected {
				t.Errorf("evidence matrix digest for %s is %s, actual %s", target, expected, actual)
			}
		}
	}
}

func TestScopeFrozenTableKeepsAdr0029Boundaries(t *testing.T) {
	scope := readFixtureFile(t, "docs/scope.md")
	for _, want := range []string{
		"ADR 0029",
		"activeLoop",
		"`extender`",
		"`lease-controller`",
		"`lease-gate-controller`",
		"`collector`",
		"Active-loop packaging and deployment",
		"active-engineering",
		"hack/build-images.sh",
		"hack/verify-chart.sh",
		"Kustomize closed-loop deployment",
		"Supply-chain certification",
		"High availability and multi-cluster",
		"ADR 0032",
		"single-cluster multi-node",
		"DRA and MIG",
	} {
		if !strings.Contains(scope, want) {
			t.Errorf("docs/scope.md is missing ADR 0029 scope term %q", want)
		}
	}
}
