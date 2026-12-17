package upstreamcomparison

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func testWorkload() []byte {
	return []byte("pod_id,arrival_ms,memory_mib,tenant,sensitive\npod-0,0,1024,a,0\n")
}

func workloadSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validManifest() Manifest {
	return Manifest{
		Scheduler: "hami",
		Version:   "v2.6.0",
		Image: Image{
			Repository: "registry.example/upstream/hami",
			Digest:     "sha256:" + strings.Repeat("a", 64),
		},
		Chart: Chart{Name: "hami", Version: "2.6.0"},
		Hardware: Hardware{
			GPUModel:  "recorded-gpu",
			GPUCount:  4,
			Driver:    "535.104.05",
			NodeCount: 1,
		},
		Workload: Workload{
			CSV:    "experiments/upstream-comparison/workload.csv",
			SHA256: workloadSHA(testWorkload()),
		},
		Config: Config{MarginMiB: 512, MaxAge: "10s"},
		Runs:   5,
		Metrics: map[string]string{
			"placementRate":      "bound pods divided by offered pods",
			"startupFailures":    "bound pods that fail before the first workload step",
			"completion":         "pods that finish before the deadline",
			"deadlineMisses":     "pods that finish after the deadline or not at all",
			"p95DecisionLatency": "extender or plugin decision p95",
			"idleOccupancy":      "card-seconds held without active work",
		},
		Operator: Operator{
			ApprovedBy:  "owner",
			ApprovedAt:  "2026-12-16T10:00:00Z",
			Environment: "comparison-cluster/namespace",
		},
		RawLogs: "runs/hami-run-1/logs/",
	}
}

func manifestJSON(t *testing.T, manifest Manifest) []byte {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func manifestObject(t *testing.T, manifest Manifest) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal(manifestJSON(t, manifest), &object); err != nil {
		t.Fatal(err)
	}
	return object
}

func TestValidateManifestAcceptsValidJSON(t *testing.T) {
	m := validManifest()
	if err := ValidateManifest(manifestJSON(t, m), testWorkload()); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	m.Operator.ApprovedAt = "2026-12-16"
	if err := ValidateManifest(manifestJSON(t, m), testWorkload()); err != nil {
		t.Fatalf("date-only approvedAt rejected: %v", err)
	}
}

func TestValidateManifestRejectsInvalidManifests(t *testing.T) {
	cases := []struct {
		name       string
		mutate     func(map[string]any)
		wantSubstr string
	}{
		{
			name:       "unknown top-level field",
			mutate:     func(m map[string]any) { m["extra"] = "not allowed" },
			wantSubstr: "unknown field",
		},
		{
			name: "unknown nested field",
			mutate: func(m map[string]any) {
				m["image"].(map[string]any)["tag"] = "latest"
			},
			wantSubstr: "unknown field",
		},
		{
			name:       "unsupported scheduler",
			mutate:     func(m map[string]any) { m["scheduler"] = "other-scheduler" },
			wantSubstr: "scheduler",
		},
		{
			name:       "empty version",
			mutate:     func(m map[string]any) { m["version"] = " " },
			wantSubstr: "version is required",
		},
		{
			name: "tag without digest",
			mutate: func(m map[string]any) {
				m["image"].(map[string]any)["digest"] = "v2.6.0"
			},
			wantSubstr: "image.digest",
		},
		{
			name: "uppercase digest",
			mutate: func(m map[string]any) {
				m["image"].(map[string]any)["digest"] = "sha256:" + strings.Repeat("A", 64)
			},
			wantSubstr: "image.digest",
		},
		{
			name: "missing chart version",
			mutate: func(m map[string]any) {
				m["chart"].(map[string]any)["version"] = ""
			},
			wantSubstr: "chart.name and chart.version",
		},
		{
			name: "zero gpu count",
			mutate: func(m map[string]any) {
				m["hardware"].(map[string]any)["gpuCount"] = 0
			},
			wantSubstr: "hardware.gpuCount",
		},
		{
			name: "workload digest mismatch",
			mutate: func(m map[string]any) {
				m["workload"].(map[string]any)["sha256"] = strings.Repeat("0", 64)
			},
			wantSubstr: "does not match workload file",
		},
		{
			name: "noncanonical workload path",
			mutate: func(m map[string]any) {
				m["workload"].(map[string]any)["csv"] = "other/workload.csv"
			},
			wantSubstr: "protocol requires workload.csv",
		},
		{
			name: "unclean workload path",
			mutate: func(m map[string]any) {
				m["workload"].(map[string]any)["csv"] = "experiments/../experiments/upstream-comparison/workload.csv"
			},
			wantSubstr: "clean path",
		},
		{
			name: "negative margin",
			mutate: func(m map[string]any) {
				m["config"].(map[string]any)["marginMiB"] = -1
			},
			wantSubstr: "marginMiB",
		},
		{
			name: "invalid max age",
			mutate: func(m map[string]any) {
				m["config"].(map[string]any)["maxAge"] = "ten seconds"
			},
			wantSubstr: "config.maxAge",
		},
		{
			name: "negative max age",
			mutate: func(m map[string]any) {
				m["config"].(map[string]any)["maxAge"] = "-1s"
			},
			wantSubstr: "config.maxAge",
		},
		{
			name:       "zero runs",
			mutate:     func(m map[string]any) { m["runs"] = 0 },
			wantSubstr: "runs must be >= 1",
		},
		{
			name:       "empty metrics",
			mutate:     func(m map[string]any) { m["metrics"] = map[string]any{} },
			wantSubstr: "at least one metric",
		},
		{
			name: "blank metric definition",
			mutate: func(m map[string]any) {
				m["metrics"].(map[string]any)["completion"] = " "
			},
			wantSubstr: "metrics entries",
		},
		{
			name: "non-string metric definition",
			mutate: func(m map[string]any) {
				m["metrics"].(map[string]any)["completion"] = 42
			},
			wantSubstr: "decode",
		},
		{
			name: "missing operator approval",
			mutate: func(m map[string]any) {
				m["operator"].(map[string]any)["approvedBy"] = ""
			},
			wantSubstr: "operator.approvedBy",
		},
		{
			name: "invalid operator timestamp",
			mutate: func(m map[string]any) {
				m["operator"].(map[string]any)["approvedAt"] = "yesterday"
			},
			wantSubstr: "operator.approvedAt",
		},
		{
			name:       "empty raw logs",
			mutate:     func(m map[string]any) { m["rawLogs"] = "" },
			wantSubstr: "rawLogs is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			object := manifestObject(t, validManifest())
			tc.mutate(object)
			data, err := json.Marshal(object)
			if err != nil {
				t.Fatal(err)
			}
			err = ValidateManifest(data, testWorkload())
			if err == nil {
				t.Fatalf("manifest accepted, want error containing %q", tc.wantSubstr)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSubstr)
			}
		})
	}
}

func TestValidateManifestRejectsBadEnvelopes(t *testing.T) {
	valid := manifestJSON(t, validManifest())
	for _, tc := range []struct {
		name string
		data []byte
		csv  []byte
	}{
		{"malformed json", []byte("{"), testWorkload()},
		{"trailing json", append(append([]byte(nil), valid...), []byte(" {}")...), testWorkload()},
		{"empty workload", valid, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateManifest(tc.data, tc.csv); err == nil {
				t.Fatal("manifest accepted, want error")
			}
		})
	}
}

func TestValidateManifestFile(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.json")
	workloadPath := filepath.Join(dir, "workload.csv")
	manifest := validManifest()
	manifest.Workload.CSV = workloadPath
	manifest.Deviation = "test fixture outside the canonical workload path"
	if err := os.WriteFile(manifestPath, manifestJSON(t, manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workloadPath, testWorkload(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateManifestFile(manifestPath, workloadPath); err != nil {
		t.Fatalf("ValidateManifestFile: %v", err)
	}
	if err := ValidateManifestFile("", workloadPath); err == nil {
		t.Fatal("ValidateManifestFile accepted an empty manifest path")
	}
	if err := ValidateManifestFile(manifestPath, filepath.Join(dir, "missing.csv")); err == nil {
		t.Fatal("ValidateManifestFile accepted a missing workload")
	}
	mismatch := validManifest()
	mismatch.Workload.CSV = filepath.Join(dir, "declared.csv")
	mismatch.Deviation = "test fixture outside the canonical workload path"
	if err := os.WriteFile(manifestPath, manifestJSON(t, mismatch), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateManifestFile(manifestPath, workloadPath); err == nil || !strings.Contains(err.Error(), "does not match supplied workload path") {
		t.Fatalf("mismatched declared path error = %v", err)
	}
}

func TestValidateManifestProtocolConstraintsAndDeviation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"gpu count", func(m *Manifest) { m.Hardware.GPUCount = 2 }},
		{"node count", func(m *Manifest) { m.Hardware.NodeCount = 2 }},
		{"run count", func(m *Manifest) { m.Runs = 3 }},
		{"missing metric", func(m *Manifest) { delete(m.Metrics, "p95DecisionLatency") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := validManifest()
			tc.mutate(&manifest)
			err := ValidateManifest(manifestJSON(t, manifest), testWorkload())
			if err == nil || !strings.Contains(err.Error(), "deviation") {
				t.Fatalf("protocol violation err = %v, want deviation requirement", err)
			}
			manifest.Deviation = "owner-approved deviation recorded in run bundle"
			if err := ValidateManifest(manifestJSON(t, manifest), testWorkload()); err != nil {
				t.Fatalf("recorded deviation rejected: %v", err)
			}
		})
	}
}

func TestManifestSchemaMatchesStructFields(t *testing.T) {
	data, err := os.ReadFile("manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	manifestType := reflect.TypeOf(Manifest{})
	structFields := make([]string, 0, manifestType.NumField())
	for i := 0; i < manifestType.NumField(); i++ {
		tag := strings.Split(manifestType.Field(i).Tag.Get("json"), ",")[0]
		structFields = append(structFields, tag)
	}
	properties := make([]string, 0, len(schema.Properties))
	propertySet := make(map[string]bool, len(schema.Properties))
	for name := range schema.Properties {
		properties = append(properties, name)
		propertySet[name] = true
	}
	sort.Strings(properties)
	sort.Strings(structFields)
	if !reflect.DeepEqual(properties, structFields) {
		t.Fatalf("schema properties = %v, manifest struct fields = %v", properties, structFields)
	}
	required := make(map[string]bool, len(schema.Required))
	for _, name := range schema.Required {
		if !propertySet[name] {
			t.Fatalf("schema required field %q has no property", name)
		}
		required[name] = true
	}
	if required["deviation"] {
		t.Fatal("optional deviation field must not be schema-required")
	}
	enum := schema.Properties["scheduler"].Enum
	allowed := make([]string, 0, len(allowedSchedulers))
	for name := range allowedSchedulers {
		allowed = append(allowed, name)
	}
	sort.Strings(enum)
	sort.Strings(allowed)
	if !reflect.DeepEqual(enum, allowed) {
		t.Fatalf("schema scheduler enum = %v, validator allowed = %v", enum, allowed)
	}
}
