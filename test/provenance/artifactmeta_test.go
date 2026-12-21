package provenance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var artifactSidecarFields = map[string]bool{
	"schema":             true,
	"artifact_path":      true,
	"artifact_sha256":    true,
	"source_commit":      true,
	"working_tree_state": true,
	"generated_at":       true,
	"command":            true,
	"runner":             true,
	"go_version":         true,
	"goos":               true,
	"goarch":             true,
	"cpu":                true,
}

func readArtifactSidecarStrict(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		t.Fatalf("%s: decode: %v", path, err)
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		t.Fatalf("%s: sidecar must be a JSON object", path)
	}
	values := make(map[string]string, len(artifactSidecarFields))
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			t.Fatalf("%s: decode key: %v", path, err)
		}
		key, ok := token.(string)
		if !ok {
			t.Fatalf("%s: sidecar key is not a string", path)
		}
		if !artifactSidecarFields[key] {
			t.Fatalf("%s: unknown sidecar field %q", path, key)
		}
		if _, exists := values[key]; exists {
			t.Fatalf("%s: duplicate sidecar field %q", path, key)
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			t.Fatalf("%s: decode field %q: %v", path, key, err)
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '"' {
			t.Fatalf("%s: sidecar field %q must be a JSON string", path, key)
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatalf("%s: decode field %q: %v", path, key, err)
		}
		values[key] = value
	}
	token, err = decoder.Token()
	if err != nil {
		t.Fatalf("%s: decode end: %v", path, err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '}' {
		t.Fatalf("%s: sidecar object is not closed", path)
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			t.Fatalf("%s: trailing JSON value", path)
		}
		t.Fatalf("%s: trailing data: %v", path, err)
	}
	for key := range artifactSidecarFields {
		value, ok := values[key]
		if !ok {
			t.Fatalf("%s: missing required field %q", path, key)
		}
		if strings.TrimSpace(value) == "" {
			t.Fatalf("%s: required field %q is empty", path, key)
		}
	}
	return values
}

func artifactSidecarSHA256(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func hasParentPathSegment(value string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

func isArtifactLowerHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// TestArtifactSidecarsAreValid checks every checked-in artifact sidecar under
// experiments/. Historical CSVs without sidecars are intentionally allowed;
// only sidecars that exist are validated against their adjacent artifact.
func TestArtifactSidecarsAreValid(t *testing.T) {
	root := repoRoot(t)
	experimentsDir := filepath.Join(root, "experiments")
	found := 0
	err := filepath.WalkDir(experimentsDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			name := entry.Name()
			if name == ".git" || name == ".site" || name == "dist" || name == "bin" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".meta.json") {
			return nil
		}
		found++
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		values := readArtifactSidecarStrict(t, path)
		if values["schema"] != "artifactmeta/v1" {
			t.Errorf("%s: schema = %q, want artifactmeta/v1", rel, values["schema"])
		}

		expectedArtifact := strings.TrimSuffix(rel, ".meta.json")
		if values["artifact_path"] != expectedArtifact {
			t.Errorf("%s: artifact_path = %q, want adjacent artifact %q", rel, values["artifact_path"], expectedArtifact)
		}
		if strings.ContainsAny(values["artifact_path"], "\\:\r\n\x00") ||
			strings.HasPrefix(values["artifact_path"], "/") ||
			hasParentPathSegment(values["artifact_path"]) {
			t.Errorf("%s: artifact_path %q is not a portable relative slash path", rel, values["artifact_path"])
		}
		artifactFile := filepath.Join(root, filepath.FromSlash(expectedArtifact))
		info, err := os.Stat(artifactFile)
		if err != nil {
			t.Errorf("%s: artifact %s: %v", rel, expectedArtifact, err)
		} else if info.IsDir() {
			t.Errorf("%s: artifact %s is a directory", rel, expectedArtifact)
		} else if got, want := artifactSidecarSHA256(t, artifactFile), values["artifact_sha256"]; got != want {
			t.Errorf("%s: artifact_sha256 = %s, actual %s", rel, want, got)
		}
		if !isArtifactLowerHex(values["artifact_sha256"], 64) {
			t.Errorf("%s: artifact_sha256 %q is not 64 lowercase hex characters", rel, values["artifact_sha256"])
		}
		if commit := values["source_commit"]; commit != "unknown" && !isArtifactLowerHex(commit, 40) {
			t.Errorf("%s: source_commit %q must be unknown or a 40-character lowercase commit hash", rel, commit)
		}
		switch values["working_tree_state"] {
		case "clean", "dirty", "unknown":
		default:
			t.Errorf("%s: working_tree_state %q is not clean, dirty, or unknown", rel, values["working_tree_state"])
		}
		parsed, err := time.Parse(time.RFC3339Nano, values["generated_at"])
		if err != nil || parsed.IsZero() {
			t.Errorf("%s: generated_at %q is not a non-zero RFC3339 timestamp", rel, values["generated_at"])
		}
		for _, field := range []string{"command", "runner", "go_version", "goos", "goarch", "cpu"} {
			if strings.ContainsAny(values[field], "\r\n\x00") {
				t.Errorf("%s: field %s must be a single line", rel, field)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Log("no artifact sidecars present; historical CSVs do not require sidecars")
	}
}

// TestDenseRepeatArtifactsHaveSidecars pins the new repeat artifacts to the
// sidecar convention. It does not require retroactive sidecars for historical
// frozen CSVs.
func TestDenseRepeatArtifactsHaveSidecars(t *testing.T) {
	root := repoRoot(t)
	for _, artifact := range []string{
		"experiments/dense-capacity/data/dense-capacity-repeat.csv",
		"experiments/dense-sensitivity/data/dense-sensitivity-repeat.csv",
	} {
		artifactFile := filepath.Join(root, filepath.FromSlash(artifact))
		if _, err := os.Stat(artifactFile); err != nil {
			t.Fatalf("repeat artifact %s: %v", artifact, err)
		}
		sidecar := artifactFile + ".meta.json"
		if _, err := os.Stat(sidecar); err != nil {
			t.Fatalf("repeat artifact %s is missing sidecar %s.meta.json: %v", artifact, artifact, err)
		}
	}
}

// TestRefinementExperimentArtifactsHaveCleanSidecars requires every CSV in the
// refinement-wave experiment directories to have a clean artifactmeta sidecar.
// Historical experiment directories outside this list keep their existing
// allowlists and are not retroactively annotated.
func TestRefinementExperimentArtifactsHaveCleanSidecars(t *testing.T) {
	root := repoRoot(t)
	dirs := []string{
		"deadline-queue", "duration-fairness", "hold-safe", "integrated-stress",
		"lifecycle-evidence", "telemetry-queue", "binding-freshness",
		"contract-model-v2", "slice-accounting", "lease-identity",
		"controller-progress", "strict-hard-end", "contract-model-v3",
	}
	found := 0
	for _, dir := range dirs {
		dataDir := filepath.Join(root, "experiments", dir, "data")
		entries, err := os.ReadDir(dataDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".csv") {
				continue
			}
			found++
			rel := filepath.ToSlash(filepath.Join("experiments", dir, "data", entry.Name()))
			sidecarPath := filepath.Join(dataDir, entry.Name()+".meta.json")
			if _, err := os.Stat(sidecarPath); err != nil {
				t.Errorf("%s is missing clean sidecar %s.meta.json: %v", rel, rel, err)
				continue
			}
			values := readArtifactSidecarStrict(t, sidecarPath)
			if values["working_tree_state"] != "clean" {
				t.Errorf("%s: working_tree_state = %q, want clean", rel, values["working_tree_state"])
			}
		}
	}
	if found == 0 {
		t.Fatal("no refinement-wave experiment CSVs found to verify")
	}
}
