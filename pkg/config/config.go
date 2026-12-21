// Package config defines the public configuration surface.
//
// The surface is deliberately small. A mechanism that is not implemented does
// not get a switch.
package config

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
)

// Config is the root configuration.
type Config struct {
	Version   string          `json:"config_version"`
	Cluster   ClusterConfig   `json:"cluster"`
	Telemetry TelemetryConfig `json:"telemetry"`
	Reconcile ReconcileConfig `json:"reconcile"`
	Scoring   ScoringConfig   `json:"scoring"`
	Topology  *TopologyConfig `json:"topology,omitempty"`
	// FormPolicy optionally enforces Card.Form. Empty and "legacy" preserve
	// the existing aggregate behavior; "strict" opts into exclusive full-card
	// whole/vgpu leases and fails closed on empty/unknown forms.
	FormPolicy feasibility.FormPolicy `json:"form_policy,omitempty"`
}

// ClusterConfig describes the simulated or observed cluster for documentation
// and offline tooling. The HTTP extender and admission services receive cards
// per request or from snapshots and do not read these fields at runtime.
type ClusterConfig struct {
	Nodes        int   `json:"nodes"`
	CardsPerNode int   `json:"cards_per_node"`
	MemoryMiB    int64 `json:"memory_mib"`
	SliceCount   int   `json:"slice_count"`
}

// TelemetryConfig controls freshness for the telemetry adapter. The gate
// checks the sample timestamp against MaxAge; an adapter that writes samples
// must stamp MeasuredAtMillis.
type TelemetryConfig struct {
	MaxAge Duration `json:"max_age"`
	// SampleInterval documents the collector cadence. The gate reads MaxAge,
	// not SampleInterval; the collector script controls its own timer.
	SampleInterval Duration `json:"sample_interval"`
}

// Duration is a time.Duration that accepts either a Go duration string
// ("10s") or an integer nanosecond count in JSON.
type Duration time.Duration

// Milliseconds returns the duration in milliseconds.
func (d Duration) Milliseconds() int64 {
	return time.Duration(d).Milliseconds()
}

// String returns the Go duration form.
func (d Duration) String() string {
	return time.Duration(d).String()
}

// UnmarshalJSON accepts "10s" or a number of nanoseconds.
func (d *Duration) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		parsed, err := time.ParseDuration(text)
		if err != nil {
			return err
		}
		*d = Duration(parsed)
		return nil
	}
	var nanos int64
	if err := json.Unmarshal(data, &nanos); err != nil {
		return err
	}
	*d = Duration(nanos)
	return nil
}

// MarshalJSON writes the Go duration form.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

// ReconcileConfig controls the pre-bind gate. Enabled is read by the extender
// CLI at startup when -config is passed; runtime changes go through the admin
// API and are process-local.
type ReconcileConfig struct {
	Enabled   bool  `json:"enabled"`
	MarginMiB int64 `json:"margin_mib"`
	// DeclaredMaxAgeMillis enables the opt-in declared-channel freshness check
	// in reconcile.Gate. Zero (default) disables it and preserves legacy results.
	DeclaredMaxAgeMillis int64 `json:"declared_max_age_millis,omitempty"`
	// RequireFreshness opts into strict freshness validation: telemetry.max_age
	// must be positive unless AllowNoMaxAge is set. Default false preserves
	// legacy behavior where max_age=0 disables the age check.
	RequireFreshness bool `json:"require_freshness,omitempty"`
	// AllowNoMaxAge explicitly permits telemetry.max_age=0 under
	// RequireFreshness. It is an unsafe opt-out and has no effect otherwise.
	AllowNoMaxAge bool `json:"allow_no_max_age,omitempty"`
	// RequireSliceAccounting opts into the measured-slice fail-closed check.
	// Default false preserves legacy result parity for cards without measured
	// slice occupancy.
	RequireSliceAccounting bool `json:"require_slice_accounting,omitempty"`
}

// ScoringConfig controls the soft score.
type ScoringConfig struct {
	InterferenceWeight float64 `json:"interference_weight"`
	GapWeight          float64 `json:"gap_weight"`
	PackingWeight      float64 `json:"packing_weight"`
}

// TopologyConfig is the opt-in fragmentation/topology policy surface. It is
// absent by default; when present with zero weights the legacy scoring path is
// unchanged. File points at a strict topology JSON declaration.
type TopologyConfig struct {
	File                string  `json:"file,omitempty"`
	FragmentationWeight float64 `json:"fragmentation_weight,omitempty"`
	TopologyWeight      float64 `json:"topology_weight,omitempty"`
}

// Default returns the documented defaults.
func Default() Config {
	return Config{
		Version:   "v1",
		Cluster:   ClusterConfig{Nodes: 1, CardsPerNode: 8, MemoryMiB: 24576, SliceCount: 4},
		Telemetry: TelemetryConfig{MaxAge: Duration(10 * time.Second), SampleInterval: Duration(time.Second)},
		Reconcile: ReconcileConfig{Enabled: true, MarginMiB: 512},
		Scoring:   ScoringConfig{InterferenceWeight: 1.0, GapWeight: 1.0, PackingWeight: 0.5},
	}
}

// Load reads and validates a JSON configuration file. Unknown fields are
// rejected so a typo cannot silently become a no-op.
func Load(path string) (Config, error) {
	var cfg Config
	file, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer func() { _ = file.Close() }()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return cfg, fmt.Errorf("config: file must contain one JSON object")
		}
		return cfg, fmt.Errorf("config: decode trailing data: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Validate rejects values that would make the gate or the score undefined.
func (c Config) Validate() error {
	if c.Version != "v1" {
		return fmt.Errorf("config: unsupported config_version %q", c.Version)
	}
	if c.Cluster.Nodes <= 0 || c.Cluster.CardsPerNode <= 0 {
		return fmt.Errorf("config: cluster nodes and cards_per_node must be > 0")
	}
	if c.Cluster.MemoryMiB <= 0 || c.Cluster.SliceCount <= 0 {
		return fmt.Errorf("config: cluster memory_mib and slice_count must be > 0")
	}
	if c.Reconcile.MarginMiB < 0 {
		return fmt.Errorf("config: reconcile.margin_mib must be >= 0")
	}
	if c.Reconcile.DeclaredMaxAgeMillis < 0 {
		return fmt.Errorf("config: reconcile.declared_max_age_millis must be >= 0")
	}
	if c.Reconcile.RequireFreshness && !c.Reconcile.AllowNoMaxAge && c.Telemetry.MaxAge <= 0 {
		return fmt.Errorf("config: reconcile.require_freshness requires telemetry.max_age > 0 unless reconcile.allow_no_max_age is true")
	}
	if c.Telemetry.MaxAge < 0 {
		return fmt.Errorf("config: telemetry.max_age must be >= 0")
	}
	if c.Telemetry.MaxAge > 0 && c.Telemetry.MaxAge.Milliseconds() == 0 {
		return fmt.Errorf("config: telemetry.max_age must be 0 or at least 1ms")
	}
	if c.Telemetry.SampleInterval <= 0 {
		return fmt.Errorf("config: telemetry.sample_interval must be > 0")
	}
	if !finiteWeight(c.Scoring.InterferenceWeight) || !finiteWeight(c.Scoring.GapWeight) || !finiteWeight(c.Scoring.PackingWeight) {
		return fmt.Errorf("config: scoring weights must be finite and >= 0")
	}
	total := c.Scoring.InterferenceWeight + c.Scoring.GapWeight + c.Scoring.PackingWeight
	if total <= 0 || math.IsInf(total, 0) {
		return fmt.Errorf("config: at least one scoring weight must be > 0 and the sum must be finite")
	}
	if c.Topology != nil {
		if !finiteWeight(c.Topology.FragmentationWeight) || !finiteWeight(c.Topology.TopologyWeight) {
			return fmt.Errorf("config: topology weights must be finite and >= 0")
		}
		if math.IsInf(c.Topology.FragmentationWeight+c.Topology.TopologyWeight, 0) {
			return fmt.Errorf("config: topology weight sum must be finite")
		}
	}
	if err := c.FormPolicy.Validate(); err != nil {
		return fmt.Errorf("config: form_policy: %w", err)
	}
	return nil
}

func finiteWeight(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}
