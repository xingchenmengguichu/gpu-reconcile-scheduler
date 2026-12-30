package provenance

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// claimGradeDataExtensions are the checked-in result, metadata, manifest, and
// summary formats that can record claim_grade. Source and test code is
// intentionally absent: native runner shell scripts and test source contain
// claim_grade literals as writer code or negative fixtures, not archived
// results.
var claimGradeDataExtensions = map[string]bool{
	".json":   true,
	".jsonl":  true,
	".ndjson": true,
	".yaml":   true,
	".yml":    true,
	".txt":    true,
	".csv":    true,
	".tsv":    true,
}

// approvedNativeResultArchives are the only checked-in locations that may
// record claim_grade=true. Both owners run only on a clean native Linux host
// after explicit approval and write the archive manifest with provenance,
// approval, and a separate reviewer handoff:
//   - run_native_linux.sh defaults to
//     experiments/single-node/results/native-linux-<UTC timestamp>
//   - run_native_closed_loop.sh defaults to
//     experiments/single-node/results/native-closed-loop-<UTC>
//
// The approval scopes mirror NATIVE_LINUX_APPROVAL_SCOPE and
// CLOSED_LOOP_APPROVAL_SCOPE in experiments/single-node/single_node.py.
// Platform-limited, WSL2, Windows/WDDM, synthetic, kind, and legacy result
// directories are deliberately not approved.
var approvedNativeResultArchives = []struct {
	directoryPrefix string
	manifestSchema  string
	approvalScope   string
}{
	{
		directoryPrefix: "native-linux-",
		manifestSchema:  "native-linux-run/v1",
		approvalScope:   "native-linux-claim-grade",
	},
	{
		directoryPrefix: "native-closed-loop-",
		manifestSchema:  "native-closed-loop-run/v1",
		approvalScope:   "native-linux-closed-loop",
	},
}

func nativeArchiveApprovalScope(manifestSchema string) string {
	for _, approved := range approvedNativeResultArchives {
		if approved.manifestSchema == manifestSchema {
			return approved.approvalScope
		}
	}
	return ""
}

var (
	claimGradeTextPattern = regexp.MustCompile(
		`(?i)(?:^|[^A-Za-z0-9_])claim_grade["']?[ \t]*[:=,][ \t]*["']?([A-Za-z0-9_.+-]+)`,
	)
	claimGradeNativeCommitPattern   = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	claimGradeNativeChecksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// claimGradeFinding records one archived claim_grade value encountered by the
// scan. Truthy findings are rejected unless their archive has a valid native
// Linux manifest.
type claimGradeFinding struct {
	relativePath string
	location     string
	value        string
	truthy       bool
}

// TestCheckedInResultsDoNotClaimGradeWithoutNativeProvenance keeps archived
// synthetic, kind, WSL2, platform-limited, and legacy result files from being
// marked claim_grade=true. Only owner-gated native Linux runner archives under
// experiments/single-node/results/native-linux-* or
// experiments/single-node/results/native-closed-loop-* may be claim-grade, and
// only when the archive manifest records the matching native schema, passed
// status, and complete provenance. There are no claim-grade results checked in
// today; this test is the guard that keeps it that way until a verified native
// run is registered.
func TestCheckedInResultsDoNotClaimGradeWithoutNativeProvenance(t *testing.T) {
	root := repoRoot(t)
	findings := scanClaimGradeDataFiles(t, root)
	if len(findings) == 0 {
		t.Fatal("claim_grade scan found no archived metadata; expected at least the platform-limited archive")
	}
	validatedArchives := make(map[string]string)
	for _, finding := range findings {
		if !finding.truthy {
			continue
		}
		message := rejectClaimGradeFinding(t, root, finding, validatedArchives)
		if message != "" {
			t.Error(message)
		}
	}
}

func scanClaimGradeDataFiles(t *testing.T, root string) []claimGradeFinding {
	t.Helper()
	var findings []claimGradeFinding
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkError error) error {
		if walkError != nil {
			return walkError
		}
		name := entry.Name()
		if entry.IsDir() {
			switch name {
			case ".git", ".site", "bin", "dist", "node_modules", "vendor", "artifacts":
				return filepath.SkipDir
			}
			return nil
		}
		if !claimGradeDataExtensions[strings.ToLower(filepath.Ext(name))] {
			return nil
		}
		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relativePath = filepath.ToSlash(relativePath)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(bytes.ToLower(data), []byte("claim_grade")) {
			return nil
		}
		findings = append(findings, scanClaimGradeContent(relativePath, data)...)
		return nil
	})
	if err != nil {
		t.Fatalf("scan claim_grade data files: %v", err)
	}
	sort.Slice(findings, func(first, second int) bool {
		if findings[first].relativePath != findings[second].relativePath {
			return findings[first].relativePath < findings[second].relativePath
		}
		return findings[first].location < findings[second].location
	})
	return findings
}

func scanClaimGradeContent(relativePath string, data []byte) []claimGradeFinding {
	extension := strings.ToLower(filepath.Ext(relativePath))
	switch extension {
	case ".json":
		var document any
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&document); err == nil {
			return collectClaimGradeJSONFindings(relativePath, "$", document)
		}
		return scanClaimGradeText(relativePath, data)
	case ".csv", ".tsv":
		findings := scanClaimGradeDelimited(relativePath, data, extension == ".tsv")
		return append(findings, scanClaimGradeText(relativePath, data)...)
	default:
		return scanClaimGradeText(relativePath, data)
	}
}

func collectClaimGradeJSONFindings(relativePath, location string, value any) []claimGradeFinding {
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var findings []claimGradeFinding
		for _, key := range keys {
			childLocation := location + "." + key
			child := typed[key]
			if key == "claim_grade" {
				findings = append(findings, claimGradeFinding{
					relativePath: relativePath,
					location:     childLocation,
					value:        formatClaimGradeValue(child),
					truthy:       claimGradeValueIsTrue(child),
				})
			}
			findings = append(findings, collectClaimGradeJSONFindings(relativePath, childLocation, child)...)
		}
		return findings
	case []any:
		var findings []claimGradeFinding
		for index, child := range typed {
			findings = append(findings, collectClaimGradeJSONFindings(
				relativePath,
				fmt.Sprintf("%s[%d]", location, index),
				child,
			)...)
		}
		return findings
	default:
		return nil
	}
}

func scanClaimGradeText(relativePath string, data []byte) []claimGradeFinding {
	var findings []claimGradeFinding
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for index, line := range lines {
		matches := claimGradeTextPattern.FindAllStringSubmatch(line, -1)
		for _, match := range matches {
			if len(match) < 2 {
				continue
			}
			value := match[1]
			findings = append(findings, claimGradeFinding{
				relativePath: relativePath,
				location:     fmt.Sprintf("line %d", index+1),
				value:        value,
				truthy:       claimGradeStringIsTrue(value),
			})
		}
	}
	return findings
}

func scanClaimGradeDelimited(relativePath string, data []byte, tabSeparated bool) []claimGradeFinding {
	reader := csv.NewReader(bytes.NewReader(data))
	if tabSeparated {
		reader.Comma = '\t'
	}
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		return nil
	}
	columnIndex := -1
	for index, name := range records[0] {
		if strings.TrimSpace(name) == "claim_grade" {
			columnIndex = index
			break
		}
	}
	if columnIndex < 0 {
		return nil
	}
	var findings []claimGradeFinding
	for rowIndex, record := range records[1:] {
		if columnIndex >= len(record) {
			continue
		}
		value := strings.TrimSpace(record[columnIndex])
		if value == "" {
			continue
		}
		findings = append(findings, claimGradeFinding{
			relativePath: relativePath,
			location:     fmt.Sprintf("row %d column claim_grade", rowIndex+2),
			value:        value,
			truthy:       claimGradeStringIsTrue(value),
		})
	}
	return findings
}

func formatClaimGradeValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	default:
		return fmt.Sprint(typed)
	}
}

func claimGradeValueIsTrue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return claimGradeStringIsTrue(typed)
	case json.Number:
		parsed, err := strconv.ParseFloat(string(typed), 64)
		return err == nil && parsed != 0
	case float64:
		return typed != 0
	default:
		return false
	}
}

func claimGradeStringIsTrue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func rejectClaimGradeFinding(t *testing.T, root string, finding claimGradeFinding, validated map[string]string) string {
	t.Helper()
	archiveRoot, schema, approved := approvedNativeArchive(finding.relativePath)
	if !approved {
		return fmt.Sprintf(
			"%s (%s): claim_grade=%s is outside the approved native Linux result archives %s/native-linux-* and %s/native-closed-loop-*",
			finding.relativePath,
			finding.location,
			finding.value,
			"experiments/single-node/results",
			"experiments/single-node/results",
		)
	}
	if message, seen := validated[archiveRoot]; seen {
		if message != "" {
			return fmt.Sprintf("%s (%s): %s", finding.relativePath, finding.location, message)
		}
		return ""
	}
	message := validateNativeArchiveManifest(root, archiveRoot, schema)
	validated[archiveRoot] = message
	if message != "" {
		return fmt.Sprintf("%s (%s): %s", finding.relativePath, finding.location, message)
	}
	return ""
}

func approvedNativeArchive(relativePath string) (string, string, bool) {
	segments := strings.Split(filepath.ToSlash(relativePath), "/")
	if len(segments) < 5 ||
		segments[0] != "experiments" ||
		segments[1] != "single-node" ||
		segments[2] != "results" {
		return "", "", false
	}
	directory := segments[3]
	for _, approved := range approvedNativeResultArchives {
		if strings.HasPrefix(directory, approved.directoryPrefix) &&
			len(directory) > len(approved.directoryPrefix) {
			return strings.Join(segments[:4], "/"), approved.manifestSchema, true
		}
	}
	return "", "", false
}

func validateNativeArchiveManifest(root, archiveRoot, expectedSchema string) string {
	manifestPath := filepath.Join(root, filepath.FromSlash(archiveRoot), "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Sprintf("approved native archive is missing manifest.json: %v", err)
	}
	var manifest map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&manifest); err != nil {
		return fmt.Sprintf("approved native manifest is not valid JSON: %v", err)
	}
	if schema, _ := manifest["schema"].(string); schema != expectedSchema {
		return fmt.Sprintf("native archive manifest schema is %q, expected %q", schema, expectedSchema)
	}
	if status, _ := manifest["status"].(string); status != "passed" {
		return fmt.Sprintf("native archive manifest status is %q, expected passed", status)
	}
	if !claimGradeValueIsTrue(manifest["claim_grade"]) {
		return "native archive manifest does not record claim_grade=true"
	}
	if message := validateNativeManifestProvenance(manifest["provenance"]); message != "" {
		return message
	}
	expectedScope := nativeArchiveApprovalScope(expectedSchema)
	if expectedScope == "" {
		return fmt.Sprintf("native archive manifest schema %q has no approved approval scope", expectedSchema)
	}
	approval := manifest["approval"]
	if message := validateNativeManifestApproval(approval, expectedScope); message != "" {
		return message
	}
	var approvedBy any
	if record, ok := approval.(map[string]any); ok {
		approvedBy = record["approved_by"]
	}
	if message := validateNativeManifestReviewerHandoff(manifest["reviewer_handoff"], approvedBy); message != "" {
		return message
	}
	return ""
}

func validateNativeManifestProvenance(value any) string {
	provenance, ok := value.(map[string]any)
	if !ok {
		return "native archive manifest provenance is missing or not an object"
	}
	wanted := map[string]bool{"git_commit": true, "tracked_tree": true, "scripts": true}
	if len(provenance) != len(wanted) {
		return "native archive manifest provenance must contain exactly git_commit, tracked_tree, and scripts"
	}
	for key := range wanted {
		if _, present := provenance[key]; !present {
			return fmt.Sprintf("native archive manifest provenance is missing %s", key)
		}
	}
	gitCommit, _ := provenance["git_commit"].(string)
	if !claimGradeNativeCommitPattern.MatchString(gitCommit) {
		return fmt.Sprintf("native archive manifest provenance git_commit %q is not a commit hash", gitCommit)
	}
	trackedTree, _ := provenance["tracked_tree"].(string)
	if trackedTree != "clean" {
		return fmt.Sprintf("native archive manifest provenance tracked_tree %q must be clean for claim-grade evidence", trackedTree)
	}
	scripts, ok := provenance["scripts"].(map[string]any)
	if !ok || len(scripts) == 0 {
		return "native archive manifest provenance scripts must be a non-empty object"
	}
	for scriptPath, digestValue := range scripts {
		if !isNormalizedRelativePath(scriptPath) {
			return fmt.Sprintf("native archive manifest provenance script path %q is not a normalized relative path", scriptPath)
		}
		digest, _ := digestValue.(string)
		if !claimGradeNativeChecksumPattern.MatchString(digest) {
			return fmt.Sprintf("native archive manifest provenance script %q digest %q is not a lowercase SHA-256 hex digest", scriptPath, digest)
		}
	}
	return ""
}

func validateNativeManifestApproval(value any, expectedScope string) string {
	approval, ok := value.(map[string]any)
	if !ok {
		return "native archive manifest approval is missing or not an object"
	}
	for _, field := range []string{"approved_by", "approval_reference", "approval_scope"} {
		text, _ := approval[field].(string)
		if strings.TrimSpace(text) == "" {
			return fmt.Sprintf("native archive manifest approval field %s is missing", field)
		}
	}
	scope, _ := approval["approval_scope"].(string)
	if scope != expectedScope {
		return fmt.Sprintf(
			"native archive manifest approval scope %q does not match required scope %q",
			scope,
			expectedScope,
		)
	}
	return ""
}

func validateNativeManifestReviewerHandoff(value any, approvedBy any) string {
	handoff, ok := value.(map[string]any)
	if !ok {
		return "native archive manifest reviewer handoff is missing or not an object"
	}
	for _, field := range []string{"reviewer", "handoff_reference"} {
		text, _ := handoff[field].(string)
		if strings.TrimSpace(text) == "" {
			return fmt.Sprintf("native archive manifest reviewer handoff field %s is missing", field)
		}
	}
	selfAttestation, ok := handoff["self_attestation"].(bool)
	if !ok || selfAttestation {
		return "native archive manifest reviewer handoff must record self_attestation=false"
	}
	reviewer, _ := handoff["reviewer"].(string)
	approver, _ := approvedBy.(string)
	reviewer = strings.TrimSpace(reviewer)
	approver = strings.TrimSpace(approver)
	if approver != "" && strings.EqualFold(reviewer, approver) {
		return "native archive manifest reviewer handoff must be separate from approved_by"
	}
	return ""
}

func isNormalizedRelativePath(value string) bool {
	if value == "" || strings.Contains(value, "\\") || strings.HasPrefix(value, "/") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// TestClaimGradeGuardRejectsArchivedTrueValues exercises the guard helper on a
// small synthetic tree: platform-limited, legacy summary, and malformed native
// archives are rejected; a complete approved native archive is accepted; and
// runner or test source code containing claim_grade literals is ignored.
func TestClaimGradeGuardRejectsArchivedTrueValues(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "experiments/single-node/platform-limited/wsl2-test/manifest.json",
		[]byte(`{"claim_grade": true}`))
	writeTestFile(t, root, "experiments/active-loop/summary.txt",
		[]byte("claim_grade=true\n"))
	writeTestFile(t, root, "experiments/single-node/results/native-linux-bad/manifest.json",
		[]byte(`{"schema":"native-linux-run/v1","status":"passed","claim_grade":true}`))
	writeTestFile(t, root, "experiments/single-node/results/native-linux-good/manifest.json",
		marshalTestManifest(t, validNativeArchiveManifest("native-linux-run/v1")))
	writeTestFile(t, root, "experiments/single-node/results/native-linux-good/collect/metadata.json",
		[]byte(`{"claim_grade": true}`))
	writeTestFile(t, root, "experiments/single-node/results/native-closed-loop-good/manifest.json",
		marshalTestManifest(t, validNativeArchiveManifest("native-closed-loop-run/v1")))
	writeTestFile(t, root, "experiments/single-node/results/native-closed-loop-good/closed-loop/metadata.json",
		[]byte(`{"claim_grade": true}`))
	writeTestFile(t, root, "experiments/single-node/env/run_native_linux.sh",
		[]byte(`"claim_grade": True`))
	writeTestFile(t, root, "experiments/single-node/test_single_node.py",
		[]byte(`"claim_grade": True`))

	findings := scanClaimGradeDataFiles(t, root)
	validated := make(map[string]string)
	var rejected []string
	for _, finding := range findings {
		if !finding.truthy {
			continue
		}
		if message := rejectClaimGradeFinding(t, root, finding, validated); message != "" {
			rejected = append(rejected, message)
		}
	}
	if len(rejected) != 3 {
		t.Fatalf("rejected %d findings, want 3: %v", len(rejected), rejected)
	}
	joined := strings.Join(rejected, "\n")
	for _, want := range []string{
		"experiments/single-node/platform-limited/wsl2-test/manifest.json",
		"experiments/active-loop/summary.txt",
		"experiments/single-node/results/native-linux-bad/manifest.json",
		"outside the approved native Linux result archives",
		"missing or not an object",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("rejections are missing %q:\n%s", want, joined)
		}
	}
	for _, ignored := range []string{
		"run_native_linux.sh",
		"test_single_node.py",
	} {
		if strings.Contains(joined, ignored) {
			t.Errorf("guard must ignore source code %q:\n%s", ignored, joined)
		}
	}
	if validated["experiments/single-node/results/native-linux-good"] != "" {
		t.Errorf("approved native archive was rejected: %s", validated["experiments/single-node/results/native-linux-good"])
	}
	if validated["experiments/single-node/results/native-closed-loop-good"] != "" {
		t.Errorf("approved closed-loop native archive was rejected: %s", validated["experiments/single-node/results/native-closed-loop-good"])
	}
}

func validNativeArchiveManifest(schema string) map[string]any {
	return map[string]any{
		"schema":      schema,
		"status":      "passed",
		"claim_grade": true,
		"provenance": map[string]any{
			"git_commit":   "0123456789abcdef0123456789abcdef01234567",
			"tracked_tree": "clean",
			"scripts": map[string]any{
				"experiments/single-node/harness.py": strings.Repeat("a", 64),
			},
		},
		"approval": map[string]any{
			"approved_by":        "owner-approver",
			"approval_reference": "owner-approval-001",
			"approval_scope":     nativeArchiveApprovalScope(schema),
		},
		"reviewer_handoff": map[string]any{
			"reviewer":          "reviewer-name",
			"handoff_reference": "handoff-001",
			"self_attestation":  false,
		},
	}
}

func marshalTestManifest(t *testing.T, manifest map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestNativeClaimGradeManifestRequiresCompleteEvidence(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		mutate func(manifest map[string]any)
		want   string
	}{
		{
			name:   "dirty tracked tree",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				manifest["provenance"].(map[string]any)["tracked_tree"] = "dirty"
			},
			want: "tracked_tree",
		},
		{
			name:   "missing approval",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				delete(manifest, "approval")
			},
			want: "approval",
		},
		{
			name:   "incomplete approval",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				delete(manifest["approval"].(map[string]any), "approval_reference")
			},
			want: "approval field approval_reference",
		},
		{
			name:   "wrong approval scope",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				manifest["approval"].(map[string]any)["approval_scope"] = "native-linux-closed-loop"
			},
			want: "approval scope",
		},
		{
			name:   "missing reviewer handoff",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				delete(manifest, "reviewer_handoff")
			},
			want: "reviewer handoff",
		},
		{
			name:   "incomplete reviewer handoff",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				delete(manifest["reviewer_handoff"].(map[string]any), "handoff_reference")
			},
			want: "reviewer handoff field handoff_reference",
		},
		{
			name:   "self attested reviewer",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				manifest["reviewer_handoff"].(map[string]any)["self_attestation"] = true
			},
			want: "self_attestation=false",
		},
		{
			name:   "reviewer equals approved by case insensitive",
			schema: "native-linux-run/v1",
			mutate: func(manifest map[string]any) {
				manifest["reviewer_handoff"].(map[string]any)["reviewer"] = "Owner-Approver"
			},
			want: "separate from approved_by",
		},
		{
			name:   "closed loop wrong approval scope",
			schema: "native-closed-loop-run/v1",
			mutate: func(manifest map[string]any) {
				manifest["approval"].(map[string]any)["approval_scope"] = "native-linux-claim-grade"
			},
			want: "approval scope",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			manifest := validNativeArchiveManifest(testCase.schema)
			testCase.mutate(manifest)
			archiveRoot := "experiments/single-node/results/native-linux-case"
			if testCase.schema == "native-closed-loop-run/v1" {
				archiveRoot = "experiments/single-node/results/native-closed-loop-case"
			}
			writeTestFile(
				t,
				root,
				archiveRoot+"/manifest.json",
				marshalTestManifest(t, manifest),
			)
			message := validateNativeArchiveManifest(root, archiveRoot, testCase.schema)
			if message == "" {
				t.Fatal("incomplete native archive manifest was accepted")
			}
			if !strings.Contains(message, testCase.want) {
				t.Errorf("rejection %q does not contain %q", message, testCase.want)
			}
		})
	}
}

func writeTestFile(t *testing.T, root, relativePath string, content []byte) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relativePath))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}
