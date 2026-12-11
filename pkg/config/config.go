// Package config defines the public configuration surface.
//
// The surface is deliberately small. Experimental mechanisms live behind
// feature gates and are off by default.
package config

import "time"

// Config is the root configuration.
type Config struct {
	Version      string           `json:"config_version"`
	Cluster      ClusterConfig    `json:"cluster"`
	Telemetry    TelemetryConfig  `json:"telemetry"`
	Reconcile    ReconcileConfig  `json:"reconcile"`
	Scoring      ScoringConfig    `json:"scoring"`
	Governance   GovernanceConfig `json:"governance"`
	Fault        FaultConfig      `json:"fault"`
	FeatureGates map[string]bool  `json:"feature_gates"`
}

// ClusterConfig describes the simulated or observed cluster.
type ClusterConfig struct {
	Nodes        int   `json:"nodes"`
	CardsPerNode int   `json:"cards_per_node"`
	MemoryMiB    int64 `json:"memory_mib"`
	SliceCount   int   `json:"slice_count"`
}

// TelemetryConfig controls freshness for the telemetry adapter. The reference
// core reads the Card.Stale flag; it does not compute sample age itself.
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

// GovernanceConfig is reserved for the governance layer. The reference ledger
// demo fixes its own trace; the core does not read these fields yet.
type GovernanceConfig struct {
	DeadlineAware  bool           `json:"deadline_aware"`
	LedgerHalfLife int            `json:"ledger_half_life"`
	TenantQuota    map[string]int `json:"tenant_quota"`
}

// FaultConfig is reserved for the retry layer. The reference core does not
// implement retries yet.
type FaultConfig struct {
	RetryLimit int           `json:"retry_limit"`
	Cooldown   time.Duration `json:"cooldown"`
}

// Default returns the documented defaults.
func Default() Config {
	return Config{
		Version:    "v1",
		Cluster:    ClusterConfig{Nodes: 1, CardsPerNode: 8, MemoryMiB: 24576, SliceCount: 4},
		Telemetry:  TelemetryConfig{MaxAge: 10 * time.Second, SampleInterval: time.Second},
		Reconcile:  ReconcileConfig{Enabled: true, MarginMiB: 512},
		Scoring:    ScoringConfig{InterferenceWeight: 1.0, AccountingWeight: 1.0, FragmentationWeight: 0.5},
		Governance: GovernanceConfig{DeadlineAware: true, LedgerHalfLife: 60},
		Fault:      FaultConfig{RetryLimit: 3, Cooldown: 5 * time.Second},
		FeatureGates: map[string]bool{
			"gang_preemption": false,
			"split_placement": false,
			"defragmentation": false,
		},
	}
}
