// Package config defines the public configuration surface.
//
// The surface is deliberately small. A mechanism that is not implemented does
// not get a switch.
package config

import (
	"fmt"
	"time"
)

// Config is the root configuration.
type Config struct {
	Version   string          `json:"config_version"`
	Cluster   ClusterConfig   `json:"cluster"`
	Telemetry TelemetryConfig `json:"telemetry"`
	Reconcile ReconcileConfig `json:"reconcile"`
	Scoring   ScoringConfig   `json:"scoring"`
}

// ClusterConfig describes the simulated or observed cluster.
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
	MaxAge         time.Duration `json:"max_age"`
	SampleInterval time.Duration `json:"sample_interval"`
}

// ReconcileConfig controls the pre-bind gate.
type ReconcileConfig struct {
	Enabled   bool  `json:"enabled"`
	MarginMiB int64 `json:"margin_mib"`
}

// ScoringConfig controls the soft score.
type ScoringConfig struct {
	InterferenceWeight  float64 `json:"interference_weight"`
	AccountingWeight    float64 `json:"accounting_weight"`
	FragmentationWeight float64 `json:"fragmentation_weight"`
}

// Default returns the documented defaults.
func Default() Config {
	return Config{
		Version:   "v1",
		Cluster:   ClusterConfig{Nodes: 1, CardsPerNode: 8, MemoryMiB: 24576, SliceCount: 4},
		Telemetry: TelemetryConfig{MaxAge: 10 * time.Second, SampleInterval: time.Second},
		Reconcile: ReconcileConfig{Enabled: true, MarginMiB: 512},
		Scoring:   ScoringConfig{InterferenceWeight: 1.0, AccountingWeight: 1.0, FragmentationWeight: 0.5},
	}
}

// Validate rejects values that would make the gate or the score undefined.
func (c Config) Validate() error {
	if c.Version != "v1" {
		return fmt.Errorf("config: unsupported config_version %q", c.Version)
	}
	if c.Reconcile.MarginMiB < 0 {
		return fmt.Errorf("config: reconcile.margin_mib must be >= 0")
	}
	if c.Telemetry.MaxAge < 0 {
		return fmt.Errorf("config: telemetry.max_age must be >= 0")
	}
	if c.Telemetry.SampleInterval <= 0 {
		return fmt.Errorf("config: telemetry.sample_interval must be > 0")
	}
	if c.Scoring.InterferenceWeight < 0 || c.Scoring.AccountingWeight < 0 || c.Scoring.FragmentationWeight < 0 {
		return fmt.Errorf("config: scoring weights must be >= 0")
	}
	if c.Scoring.InterferenceWeight+c.Scoring.AccountingWeight+c.Scoring.FragmentationWeight <= 0 {
		return fmt.Errorf("config: at least one scoring weight must be > 0")
	}
	return nil
}
