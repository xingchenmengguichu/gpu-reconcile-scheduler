package artifactmeta

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

func validMetadata() Metadata {
	return Metadata{
		Schema:           SchemaVersion,
		ArtifactPath:     "experiments/demo/data/out.csv",
		ArtifactSHA256:   strings.Repeat("a", 64),
		SourceCommit:     strings.Repeat("b", 40),
		WorkingTreeState: WorkingTreeDirty,
		GeneratedAt:      "2026-12-18T07:52:15Z",
		Command:          "go run ./experiments/demo -out experiments/demo/data/out.csv",
		Runner:           "experiments/demo",
		GoVersion:        "go1.27.5",
		GOOS:             "windows",
		GOARCH:           "amd64",
		CPU:              "example cpu",
	}
}

func TestValidateAcceptsCompleteAndExplicitUnknown(t *testing.T) {
	if err := Validate(validMetadata()); err != nil {
		t.Fatalf("valid metadata rejected: %v", err)
	}
	unknown := validMetadata()
	unknown.SourceCommit = Unknown
	unknown.WorkingTreeState = WorkingTreeUnknown
	unknown.CPU = Unknown
	if err := Validate(unknown); err != nil {
		t.Fatalf("explicit unknown metadata rejected: %v", err)
	}
}

func TestValidateRejectsInvalidFields(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Metadata)
		field  string
	}{
		{"schema", func(m *Metadata) { m.Schema = "artifactmeta/v2" }, "schema"},
		{"empty artifact path", func(m *Metadata) { m.ArtifactPath = "" }, "artifact_path"},
		{"absolute artifact path", func(m *Metadata) { m.ArtifactPath = "/tmp/out.csv" }, "artifact_path"},
		{"drive artifact path", func(m *Metadata) { m.ArtifactPath = "C:/tmp/out.csv" }, "artifact_path"},
		{"backslash artifact path", func(m *Metadata) { m.ArtifactPath = `experiments\demo\out.csv` }, "artifact_path"},
		{"parent artifact path", func(m *Metadata) { m.ArtifactPath = "../out.csv" }, "artifact_path"},
		{"unclean artifact path", func(m *Metadata) { m.ArtifactPath = "experiments//demo/out.csv" }, "artifact_path"},
		{"short sha", func(m *Metadata) { m.ArtifactSHA256 = "abcd" }, "artifact_sha256"},
		{"uppercase sha", func(m *Metadata) { m.ArtifactSHA256 = strings.Repeat("A", 64) }, "artifact_sha256"},
		{"branch commit", func(m *Metadata) { m.SourceCommit = "main" }, "source_commit"},
		{"short commit", func(m *Metadata) { m.SourceCommit = "abcdef0" }, "source_commit"},
		{"working state", func(m *Metadata) { m.WorkingTreeState = "modified" }, "working_tree_state"},
		{"empty generated at", func(m *Metadata) { m.GeneratedAt = "" }, "generated_at"},
		{"bad generated at", func(m *Metadata) { m.GeneratedAt = "2026-12-18" }, "generated_at"},
		{"empty command", func(m *Metadata) { m.Command = "  " }, "command"},
		{"multiline command", func(m *Metadata) { m.Command = "go run .\nrm -rf ." }, "command"},
		{"empty runner", func(m *Metadata) { m.Runner = "" }, "runner"},
		{"empty go version", func(m *Metadata) { m.GoVersion = "" }, "go_version"},
		{"empty goos", func(m *Metadata) { m.GOOS = "" }, "goos"},
		{"empty goarch", func(m *Metadata) { m.GOARCH = "" }, "goarch"},
		{"empty cpu", func(m *Metadata) { m.CPU = "" }, "cpu"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			metadata := validMetadata()
			testCase.mutate(&metadata)
			err := Validate(metadata)
			if err == nil {
				t.Fatal("Validate accepted invalid metadata")
			}
			if !strings.Contains(err.Error(), testCase.field) {
				t.Fatalf("Validate error %q does not name %q", err, testCase.field)
			}
		})
	}
}

func TestWriteReadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifacts", SidecarPath("out.csv"))
	metadata := validMetadata()
	if err := Write(path, metadata); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Fatal("sidecar does not end with a newline")
	}
	read, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(read, metadata) {
		t.Fatalf("round trip = %+v, want %+v", read, metadata)
	}
}

func TestReadRejectsNonStrictJSON(t *testing.T) {
	base := validMetadata()
	encoded, err := json.MarshalIndent(base, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	cases := []struct {
		name string
		data string
	}{
		{"unknown field", strings.Replace(text, `"runner":`, `"extra": "x", "runner":`, 1)},
		{"wrong case field", strings.Replace(text, `"schema"`, `"Schema"`, 1)},
		{"duplicate field", strings.Replace(text, `"schema": "artifactmeta/v1",`, `"schema": "artifactmeta/v1", "schema": "artifactmeta/v1",`, 1)},
		{"trailing value", text + "\n{}"},
		{"array top level", "[]"},
		{"null command", strings.Replace(text, `"command": "go run ./experiments/demo -out experiments/demo/data/out.csv"`, `"command": null`, 1)},
		{"empty field", strings.Replace(text, `"goos": "windows"`, `"goos": ""`, 1)},
		{"wrong type", strings.Replace(text, `"goos": "windows"`, `"goos": 42`, 1)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.csv.meta.json")
			if err := os.WriteFile(path, []byte(testCase.data), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Read(path); err == nil {
				t.Fatal("Read accepted non-strict sidecar")
			}
		})
	}
}

func TestWriteRejectsInvalidMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.csv.meta.json")
	metadata := validMetadata()
	metadata.Schema = "wrong"
	if err := Write(path, metadata); err == nil {
		t.Fatal("Write accepted invalid metadata")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid metadata created sidecar: %v", err)
	}
}

func TestCaptureDerivesMetadataAndVerifiesArtifact(t *testing.T) {
	root := t.TempDir()
	artifactPath := "experiments/demo/data/out.csv"
	artifactFile := filepath.Join(root, filepath.FromSlash(artifactPath))
	if err := os.MkdirAll(filepath.Dir(artifactFile), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("cards,started\n10,5\n")
	if err := os.WriteFile(artifactFile, content, 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 7, 52, 15, 0, time.UTC)
	metadata, err := Capture(Options{
		Root:             root,
		ArtifactPath:     artifactPath,
		Runner:           "experiments/demo",
		Command:          "go run ./experiments/demo -out experiments/demo/data/out.csv",
		SourceCommit:     "unknown",
		WorkingTreeState: WorkingTreeUnknown,
		Now:              now,
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	wantHash := hex.EncodeToString(sum[:])
	if metadata.ArtifactSHA256 != wantHash {
		t.Fatalf("artifact sha256 = %s, want %s", metadata.ArtifactSHA256, wantHash)
	}
	if metadata.GeneratedAt != "2026-12-18T07:52:15Z" {
		t.Fatalf("generated_at = %s", metadata.GeneratedAt)
	}
	if metadata.SourceCommit != Unknown || metadata.WorkingTreeState != WorkingTreeUnknown {
		t.Fatalf("unknown provenance changed: %+v", metadata)
	}
	if metadata.GoVersion != runtime.Version() || metadata.GOOS != runtime.GOOS || metadata.GOARCH != runtime.GOARCH {
		t.Fatalf("runtime environment changed: %+v", metadata)
	}
	if strings.TrimSpace(metadata.CPU) == "" {
		t.Fatal("cpu is empty")
	}

	sidecarPath := filepath.Join(root, filepath.FromSlash(SidecarPath(artifactPath)))
	if err := Write(sidecarPath, metadata); err != nil {
		t.Fatal(err)
	}
	if err := Verify(sidecarPath, root); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if err := os.WriteFile(artifactFile, []byte("drifted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Verify(sidecarPath, root); err == nil {
		t.Fatal("Verify accepted a drifted artifact")
	}
}

func TestCaptureUsesExplicitUnknownWhenGitIsUnavailable(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing-root")
	artifactFile := filepath.Join(t.TempDir(), "out.csv")
	if err := os.WriteFile(artifactFile, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	metadata, err := Capture(Options{
		Root:         root,
		ArtifactFile: artifactFile,
		ArtifactPath: "out.csv",
		Runner:       "runner",
		Command:      "command",
	})
	if err != nil {
		t.Fatal(err)
	}
	if metadata.SourceCommit != Unknown || metadata.WorkingTreeState != WorkingTreeUnknown {
		t.Fatalf("unavailable git state = %s/%s, want unknown/unknown", metadata.SourceCommit, metadata.WorkingTreeState)
	}
	if _, err := Capture(Options{Runner: "runner", Command: "command"}); err == nil {
		t.Fatal("Capture accepted missing artifact")
	}
}

func TestGitStateOnMissingDirectoryIsUnknown(t *testing.T) {
	commit, state := GitState(filepath.Join(t.TempDir(), "missing"))
	if commit != Unknown || state != WorkingTreeUnknown {
		t.Fatalf("GitState(missing) = %s/%s, want unknown/unknown", commit, state)
	}
}

func TestSchemaMatchesMetadataStruct(t *testing.T) {
	var document struct {
		Type                 string                     `json:"type"`
		AdditionalProperties bool                       `json:"additionalProperties"`
		Required             []string                   `json:"required"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(Schema(), &document); err != nil {
		t.Fatalf("schema.json is not valid JSON: %v", err)
	}
	if document.Type != "object" || document.AdditionalProperties {
		t.Fatalf("schema shape = type %q additionalProperties %v", document.Type, document.AdditionalProperties)
	}
	expected := make([]string, 0)
	typ := reflect.TypeOf(Metadata{})
	for i := 0; i < typ.NumField(); i++ {
		tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if tag != "" {
			expected = append(expected, tag)
		}
	}
	sort.Strings(expected)
	required := append([]string(nil), document.Required...)
	sort.Strings(required)
	if !reflect.DeepEqual(required, expected) {
		t.Fatalf("schema required = %v, metadata fields = %v", required, expected)
	}
	properties := make([]string, 0, len(document.Properties))
	for name := range document.Properties {
		properties = append(properties, name)
	}
	sort.Strings(properties)
	if !reflect.DeepEqual(properties, expected) {
		t.Fatalf("schema properties = %v, metadata fields = %v", properties, expected)
	}
}
