// Package upstreamcomparison validates the pinned manifest for an upstream
// same-workload comparison run. The package deliberately uses only the Go
// standard library so the repository root stays dependency-free.
package upstreamcomparison

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

var allowedSchedulers = map[string]bool{
	"hami":         true,
	"volcano":      true,
	"kueue":        true,
	"kai":          true,
	"this-project": true,
}

// Image records the pinned container image and digest for a run.
type Image struct {
	Repository string `json:"repository"`
	Digest     string `json:"digest"`
}

// Chart records the pinned chart identity and optional values override.
type Chart struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	ValuesOverrides string `json:"valuesOverrides,omitempty"`
}

// Hardware records the cluster shape used for the run.
type Hardware struct {
	GPUModel  string `json:"gpuModel"`
	GPUCount  int    `json:"gpuCount"`
	Driver    string `json:"driver"`
	NodeCount int    `json:"nodeCount"`
}

// Workload records the fixed workload path and expected SHA-256 digest.
type Workload struct {
	CSV    string `json:"csv"`
	SHA256 string `json:"sha256"`
}

// Config records the reconciliation configuration and notes for the run.
type Config struct {
	MarginMiB int64  `json:"marginMiB"`
	MaxAge    string `json:"maxAge"`
	Notes     string `json:"notes,omitempty"`
}

// Operator records the approval identity and environment for the run.
type Operator struct {
	ApprovedBy  string `json:"approvedBy"`
	ApprovedAt  string `json:"approvedAt"`
	Environment string `json:"environment"`
}

// Manifest is the pinned record for one upstream comparison run. Every field
// maps to manifest.schema.json; unknown fields are rejected during decoding.
type Manifest struct {
	Scheduler string            `json:"scheduler"`
	Version   string            `json:"version"`
	Image     Image             `json:"image"`
	Chart     Chart             `json:"chart"`
	Hardware  Hardware          `json:"hardware"`
	Workload  Workload          `json:"workload"`
	Config    Config            `json:"config"`
	Runs      int               `json:"runs"`
	Metrics   map[string]string `json:"metrics"`
	Operator  Operator          `json:"operator"`
	RawLogs   string            `json:"rawLogs"`
	// Deviation optionally records an owner-approved deviation from the default
	// four-GPU/one-node/five-run/six-metric protocol.
	Deviation string `json:"deviation,omitempty"`
}

const (
	protocolGPUCount    = 4
	protocolNodeCount   = 1
	protocolRuns        = 5
	protocolWorkloadCSV = "experiments/upstream-comparison/workload.csv"
)

var protocolMetricNames = []string{
	"placementRate", "startupFailures", "completion",
	"deadlineMisses", "p95DecisionLatency", "idleOccupancy",
}

// ValidateManifest decodes one strict JSON manifest and validates it against
// the shipped workload bytes. It rejects unknown fields, trailing JSON values,
// invalid pins, incomplete metrics/operator fields, and a workload digest that
// does not match workloadCSV.
func ValidateManifest(data, workloadCSV []byte) error {
	if len(bytes.TrimSpace(workloadCSV)) == 0 {
		return fmt.Errorf("upstream manifest: workload csv is empty")
	}
	manifest, err := decodeManifest(data)
	if err != nil {
		return err
	}
	return validateManifest(manifest, workloadCSV)
}

func decodeManifest(data []byte) (Manifest, error) {
	var manifest Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("upstream manifest: decode: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return Manifest{}, fmt.Errorf("upstream manifest: must contain one JSON object")
		}
		return Manifest{}, fmt.Errorf("upstream manifest: trailing data: %w", err)
	}
	return manifest, nil
}

func validateManifest(m Manifest, workloadCSV []byte) error {
	if !allowedSchedulers[m.Scheduler] {
		return fmt.Errorf("upstream manifest: scheduler %q is not one of hami, volcano, kueue, kai, this-project", m.Scheduler)
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("upstream manifest: version is required")
	}
	if strings.TrimSpace(m.Image.Repository) == "" {
		return fmt.Errorf("upstream manifest: image.repository is required")
	}
	if !digestPattern.MatchString(m.Image.Digest) {
		return fmt.Errorf("upstream manifest: image.digest %q must be sha256 followed by 64 lowercase hex characters", m.Image.Digest)
	}
	if strings.TrimSpace(m.Chart.Name) == "" || strings.TrimSpace(m.Chart.Version) == "" {
		return fmt.Errorf("upstream manifest: chart.name and chart.version are required")
	}
	if strings.TrimSpace(m.Hardware.GPUModel) == "" || strings.TrimSpace(m.Hardware.Driver) == "" {
		return fmt.Errorf("upstream manifest: hardware.gpuModel and hardware.driver are required")
	}
	if m.Hardware.GPUCount < 1 || m.Hardware.NodeCount < 1 {
		return fmt.Errorf("upstream manifest: hardware.gpuCount and hardware.nodeCount must be >= 1")
	}
	if strings.TrimSpace(m.Workload.CSV) == "" {
		return fmt.Errorf("upstream manifest: workload.csv is required")
	}
	if m.Workload.CSV != strings.TrimSpace(m.Workload.CSV) {
		return fmt.Errorf("upstream manifest: workload.csv must not have leading or trailing whitespace")
	}
	cleanedCSV := filepath.ToSlash(filepath.Clean(filepath.FromSlash(m.Workload.CSV)))
	if cleanedCSV != filepath.ToSlash(m.Workload.CSV) {
		return fmt.Errorf("upstream manifest: workload.csv %q must be a clean path", m.Workload.CSV)
	}
	if cleanedCSV != protocolWorkloadCSV && strings.TrimSpace(m.Deviation) == "" {
		return fmt.Errorf("upstream manifest: protocol requires workload.csv=%s unless deviation is recorded", protocolWorkloadCSV)
	}
	if !sha256Pattern.MatchString(m.Workload.SHA256) {
		return fmt.Errorf("upstream manifest: workload.sha256 %q must be 64 lowercase hex characters", m.Workload.SHA256)
	}
	sum := sha256.Sum256(workloadCSV)
	if actual := hex.EncodeToString(sum[:]); actual != m.Workload.SHA256 {
		return fmt.Errorf("upstream manifest: workload.sha256 %s does not match workload file %s", m.Workload.SHA256, actual)
	}
	if m.Config.MarginMiB < 0 {
		return fmt.Errorf("upstream manifest: config.marginMiB must be >= 0")
	}
	if strings.TrimSpace(m.Config.MaxAge) == "" {
		return fmt.Errorf("upstream manifest: config.maxAge is required")
	}
	maxAge, err := time.ParseDuration(m.Config.MaxAge)
	if err != nil || maxAge < 0 {
		return fmt.Errorf("upstream manifest: config.maxAge %q must be a non-negative Go duration", m.Config.MaxAge)
	}
	if m.Runs < 1 {
		return fmt.Errorf("upstream manifest: runs must be >= 1")
	}
	if len(m.Metrics) == 0 {
		return fmt.Errorf("upstream manifest: metrics must define at least one metric")
	}
	for name, definition := range m.Metrics {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(definition) == "" {
			return fmt.Errorf("upstream manifest: metrics entries need a non-empty name and definition")
		}
	}
	if strings.TrimSpace(m.Deviation) == "" {
		if m.Hardware.GPUCount != protocolGPUCount || m.Hardware.NodeCount != protocolNodeCount {
			return fmt.Errorf("upstream manifest: protocol requires hardware.gpuCount=%d and hardware.nodeCount=%d unless deviation is recorded", protocolGPUCount, protocolNodeCount)
		}
		if m.Runs != protocolRuns {
			return fmt.Errorf("upstream manifest: protocol requires runs=%d unless deviation is recorded", protocolRuns)
		}
		for _, name := range protocolMetricNames {
			if _, ok := m.Metrics[name]; !ok {
				return fmt.Errorf("upstream manifest: protocol metric %q is required unless deviation is recorded", name)
			}
		}
	}
	if strings.TrimSpace(m.Operator.ApprovedBy) == "" || strings.TrimSpace(m.Operator.Environment) == "" {
		return fmt.Errorf("upstream manifest: operator.approvedBy and operator.environment are required")
	}
	if _, err := parseApprovedAt(m.Operator.ApprovedAt); err != nil {
		return fmt.Errorf("upstream manifest: operator.approvedAt %q must be an RFC3339 timestamp or date-only value", m.Operator.ApprovedAt)
	}
	if strings.TrimSpace(m.RawLogs) == "" {
		return fmt.Errorf("upstream manifest: rawLogs is required")
	}
	return nil
}

func parseApprovedAt(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, nil
	}
	return time.Parse("2006-01-02", value)
}

// ValidateManifestFile reads a manifest and workload CSV from disk and
// validates the pair.
func ValidateManifestFile(manifestPath, workloadPath string) error {
	if strings.TrimSpace(manifestPath) == "" {
		return fmt.Errorf("upstream manifest: manifest path is required")
	}
	if strings.TrimSpace(workloadPath) == "" {
		return fmt.Errorf("upstream manifest: workload path is required")
	}
	manifestData, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("upstream manifest: read %s: %w", manifestPath, err)
	}
	workloadData, err := os.ReadFile(workloadPath)
	if err != nil {
		return fmt.Errorf("upstream manifest: read %s: %w", workloadPath, err)
	}
	if len(bytes.TrimSpace(workloadData)) == 0 {
		return fmt.Errorf("upstream manifest: workload csv is empty")
	}
	manifest, err := decodeManifest(manifestData)
	if err != nil {
		return err
	}
	if err := validateManifest(manifest, workloadData); err != nil {
		return err
	}
	absDeclared, err := filepath.Abs(filepath.FromSlash(manifest.Workload.CSV))
	if err != nil {
		return fmt.Errorf("upstream manifest: resolve workload.csv %q: %w", manifest.Workload.CSV, err)
	}
	absSupplied, err := filepath.Abs(workloadPath)
	if err != nil {
		return fmt.Errorf("upstream manifest: resolve workload path %q: %w", workloadPath, err)
	}
	if filepath.Clean(absDeclared) != filepath.Clean(absSupplied) {
		return fmt.Errorf("upstream manifest: workload.csv %q does not match supplied workload path %q", manifest.Workload.CSV, workloadPath)
	}
	return nil
}
