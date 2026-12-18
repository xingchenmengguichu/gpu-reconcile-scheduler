// Package artifactmeta writes and validates strict JSON sidecars for new
// experiment artifacts. A sidecar lives beside its artifact as
// <artifact>.meta.json. Historical frozen artifacts are not rewritten or
// required to have sidecars.
package artifactmeta

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"
)

const (
	// SchemaVersion is the only accepted sidecar schema identifier.
	SchemaVersion = "artifactmeta/v1"
	// Unknown is the explicit value for metadata that was not available.
	Unknown = "unknown"

	WorkingTreeClean   = "clean"
	WorkingTreeDirty   = "dirty"
	WorkingTreeUnknown = "unknown"
)

// Metadata is the strict JSON sidecar schema.
type Metadata struct {
	Schema           string `json:"schema"`
	ArtifactPath     string `json:"artifact_path"`
	ArtifactSHA256   string `json:"artifact_sha256"`
	SourceCommit     string `json:"source_commit"`
	WorkingTreeState string `json:"working_tree_state"`
	GeneratedAt      string `json:"generated_at"`
	Command          string `json:"command"`
	Runner           string `json:"runner"`
	GoVersion        string `json:"go_version"`
	GOOS             string `json:"goos"`
	GOARCH           string `json:"goarch"`
	CPU              string `json:"cpu"`
}

//go:embed schema.json
var schemaJSON []byte

// Schema returns the JSON Schema document for Metadata.
func Schema() []byte {
	return append([]byte(nil), schemaJSON...)
}

// SidecarPath returns the conventional sidecar path for an artifact path.
func SidecarPath(artifactPath string) string {
	return artifactPath + ".meta.json"
}

// HashFile returns the lowercase SHA-256 of a file.
func HashFile(filePath string) (string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("artifactmeta: open %s: %w", filePath, err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("artifactmeta: hash %s: %w", filePath, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// CPUModel returns a best-effort CPU description without starting a
// CPU-heavy workload. It falls back to "unknown" when no platform field is
// available.
func CPUModel() string {
	if value := strings.TrimSpace(os.Getenv("PROCESSOR_IDENTIFIER")); value != "" {
		return value
	}
	data, err := os.ReadFile("/proc/cpuinfo")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "model name") {
				if parts := strings.SplitN(line, ":", 2); len(parts) == 2 {
					if value := strings.TrimSpace(parts[1]); value != "" {
						return value
					}
				}
			}
		}
	}
	return Unknown
}

// GitState returns the current HEAD commit and working-tree state. Missing
// git or a non-repository directory returns explicit "unknown" values; it
// never invents a commit or a clean state.
func GitState(root string) (string, string) {
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	head, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return Unknown, WorkingTreeUnknown
	}
	commit := strings.TrimSpace(string(head))
	if !isLowerHex(commit, 40) {
		return Unknown, WorkingTreeUnknown
	}
	status, err := exec.Command("git", "-C", root, "status", "--porcelain").Output()
	if err != nil {
		return commit, WorkingTreeUnknown
	}
	if len(bytes.TrimSpace(status)) == 0 {
		return commit, WorkingTreeClean
	}
	return commit, WorkingTreeDirty
}

// Options controls Capture. Empty SourceCommit or WorkingTreeState values are
// detected from git; explicit "unknown" is recorded rather than guessed.
type Options struct {
	Root             string
	ArtifactPath     string
	ArtifactFile     string
	Runner           string
	Command          string
	SourceCommit     string
	WorkingTreeState string
	Now              time.Time
}

// Capture hashes an artifact and builds metadata from explicit options and
// the current environment. ArtifactPath is repo-relative with forward slashes;
// ArtifactFile is the filesystem file to hash (derived from Root and
// ArtifactPath when empty).
func Capture(opts Options) (Metadata, error) {
	root := opts.Root
	if root == "" {
		root = "."
	}
	artifactPath := opts.ArtifactPath
	artifactFile := opts.ArtifactFile
	if artifactPath == "" && artifactFile != "" {
		relative, err := filepath.Rel(root, artifactFile)
		if err != nil {
			return Metadata{}, fmt.Errorf("artifactmeta: relative artifact path: %w", err)
		}
		artifactPath = filepath.ToSlash(relative)
	}
	if artifactPath != "" && artifactFile == "" {
		artifactFile = filepath.Join(root, filepath.FromSlash(artifactPath))
	}
	if artifactFile == "" {
		return Metadata{}, errors.New("artifactmeta: artifact path or file is required")
	}
	digest, err := HashFile(artifactFile)
	if err != nil {
		return Metadata{}, err
	}

	sourceCommit := strings.TrimSpace(opts.SourceCommit)
	workingTreeState := strings.TrimSpace(opts.WorkingTreeState)
	if sourceCommit == "" || workingTreeState == "" {
		detectedCommit, detectedState := GitState(root)
		if sourceCommit == "" {
			sourceCommit = detectedCommit
		}
		if workingTreeState == "" {
			workingTreeState = detectedState
		}
	}
	if sourceCommit == "" {
		sourceCommit = Unknown
	}
	if workingTreeState == "" {
		workingTreeState = WorkingTreeUnknown
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	metadata := Metadata{
		Schema:           SchemaVersion,
		ArtifactPath:     artifactPath,
		ArtifactSHA256:   digest,
		SourceCommit:     sourceCommit,
		WorkingTreeState: workingTreeState,
		GeneratedAt:      now.UTC().Format(time.RFC3339),
		Command:          opts.Command,
		Runner:           opts.Runner,
		GoVersion:        runtime.Version(),
		GOOS:             runtime.GOOS,
		GOARCH:           runtime.GOARCH,
		CPU:              CPUModel(),
	}
	if err := Validate(metadata); err != nil {
		return Metadata{}, err
	}
	return metadata, nil
}

// Validate checks every required field and strict enum/format rule. It returns
// all problems it finds, not a partial success.
func Validate(metadata Metadata) error {
	var problems []string
	add := func(problem string) {
		if problem != "" {
			problems = append(problems, problem)
		}
	}
	if metadata.Schema != SchemaVersion {
		add(fmt.Sprintf("schema must be %q", SchemaVersion))
	}
	add(validateArtifactPath(metadata.ArtifactPath))
	if !isLowerHex(metadata.ArtifactSHA256, 64) {
		add("artifact_sha256 must be 64 lowercase hexadecimal characters")
	}
	if metadata.SourceCommit != Unknown && !isLowerHex(metadata.SourceCommit, 40) {
		add(fmt.Sprintf("source_commit must be %q or a 40-character lowercase commit hash", Unknown))
	}
	switch metadata.WorkingTreeState {
	case WorkingTreeClean, WorkingTreeDirty, WorkingTreeUnknown:
	default:
		add(fmt.Sprintf("working_tree_state must be %q, %q, or %q", WorkingTreeClean, WorkingTreeDirty, WorkingTreeUnknown))
	}
	if metadata.GeneratedAt == "" {
		add("generated_at is required")
	} else if parsed, err := time.Parse(time.RFC3339Nano, metadata.GeneratedAt); err != nil || parsed.IsZero() {
		add("generated_at must be a non-zero RFC3339 timestamp")
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{"command", metadata.Command},
		{"runner", metadata.Runner},
		{"go_version", metadata.GoVersion},
		{"goos", metadata.GOOS},
		{"goarch", metadata.GOARCH},
		{"cpu", metadata.CPU},
	} {
		add(validateTextField(field.name, field.value))
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("artifactmeta: %s", strings.Join(problems, "; "))
}

func validateArtifactPath(value string) string {
	if strings.TrimSpace(value) == "" {
		return "artifact_path is required"
	}
	if strings.TrimSpace(value) != value {
		return "artifact_path must not have surrounding whitespace"
	}
	if strings.ContainsAny(value, "\\:\x00\r\n") {
		return "artifact_path must be a portable relative slash path"
	}
	if strings.HasPrefix(value, "/") || value == "." || value == ".." ||
		strings.HasPrefix(value, "../") || path.Clean(value) != value {
		return "artifact_path must be a clean relative path without '..' segments"
	}
	return ""
}

func validateTextField(name, value string) string {
	if strings.TrimSpace(value) == "" {
		return name + " is required"
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return name + " must be a single line"
	}
	return ""
}

func isLowerHex(value string, length int) bool {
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

func knownFields() map[string]bool {
	fields := make(map[string]bool)
	typ := reflect.TypeOf(Metadata{})
	for i := 0; i < typ.NumField(); i++ {
		tag := typ.Field(i).Tag.Get("json")
		if tag == "" {
			continue
		}
		fields[strings.Split(tag, ",")[0]] = true
	}
	return fields
}

func checkSchemaShape(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("artifactmeta: decode: %w", err)
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return errors.New("artifactmeta: sidecar must be a JSON object")
	}
	allowed := knownFields()
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("artifactmeta: decode key: %w", err)
		}
		key, ok := token.(string)
		if !ok {
			return errors.New("artifactmeta: sidecar key must be a string")
		}
		if !allowed[key] {
			return fmt.Errorf("artifactmeta: unknown field %q", key)
		}
		if seen[key] {
			return fmt.Errorf("artifactmeta: duplicate field %q", key)
		}
		seen[key] = true
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return fmt.Errorf("artifactmeta: decode %q: %w", key, err)
		}
	}
	token, err = decoder.Token()
	if err != nil {
		return fmt.Errorf("artifactmeta: decode end: %w", err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '}' {
		return errors.New("artifactmeta: sidecar object is not closed")
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return errors.New("artifactmeta: trailing JSON value")
		}
		return fmt.Errorf("artifactmeta: trailing data: %w", err)
	}
	return nil
}

func decodeStrict(data []byte) (Metadata, error) {
	if err := checkSchemaShape(data); err != nil {
		return Metadata{}, err
	}
	var metadata Metadata
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&metadata); err != nil {
		return Metadata{}, fmt.Errorf("artifactmeta: decode: %w", err)
	}
	if err := Validate(metadata); err != nil {
		return Metadata{}, err
	}
	return metadata, nil
}

// Write validates and writes a sidecar as indented JSON with a trailing
// newline.
func Write(filePath string, metadata Metadata) error {
	if err := Validate(metadata); err != nil {
		return err
	}
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return fmt.Errorf("artifactmeta: encode: %w", err)
	}
	data = append(data, '\n')
	if dir := filepath.Dir(filePath); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("artifactmeta: create %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(filePath, data, 0o644); err != nil {
		return fmt.Errorf("artifactmeta: write %s: %w", filePath, err)
	}
	return nil
}

// Read decodes and validates a sidecar strictly: exact field names, no
// unknown or duplicate fields, no trailing JSON, and all required fields.
func Read(filePath string) (Metadata, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return Metadata{}, fmt.Errorf("artifactmeta: read %s: %w", filePath, err)
	}
	metadata, err := decodeStrict(data)
	if err != nil {
		return Metadata{}, fmt.Errorf("artifactmeta: %s: %w", filePath, err)
	}
	return metadata, nil
}

// Verify checks a sidecar and confirms the adjacent artifact still matches
// its recorded SHA-256. Root is the repository or working-tree root used to
// resolve the repo-relative artifact_path.
func Verify(sidecarPath, root string) error {
	if root == "" {
		root = "."
	}
	metadata, err := Read(sidecarPath)
	if err != nil {
		return err
	}
	artifactFile := filepath.Join(root, filepath.FromSlash(metadata.ArtifactPath))
	digest, err := HashFile(artifactFile)
	if err != nil {
		return fmt.Errorf("artifactmeta: verify %s: %w", sidecarPath, err)
	}
	if digest != metadata.ArtifactSHA256 {
		return fmt.Errorf("artifactmeta: %s: artifact %s sha256 is %s, sidecar records %s",
			sidecarPath, metadata.ArtifactPath, digest, metadata.ArtifactSHA256)
	}
	return nil
}
