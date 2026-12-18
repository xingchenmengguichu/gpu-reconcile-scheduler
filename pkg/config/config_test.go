package config

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.json")
	data := `{"config_version":"v1","cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},"telemetry":{"max_age":"5s","sample_interval":"1s"},"reconcile":{"enabled":true,"margin_mib":256},"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}}`
	if err := os.WriteFile(valid, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(valid)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Reconcile.MarginMiB != 256 || cfg.Scoring.InterferenceWeight != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	unknown := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknown, []byte(`{"config_version":"v1","unknown":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(unknown); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("unknown field error = %v", err)
	}
}

func TestLoadRejectsTrailingData(t *testing.T) {
	dir := t.TempDir()
	valid := `{"config_version":"v1","cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},"telemetry":{"max_age":"5s","sample_interval":"1s"},"reconcile":{"enabled":true,"margin_mib":256},"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}}`
	for name, body := range map[string]string{
		"second object":  valid + `{}`,
		"trailing bytes": valid + `garbage`,
		"trailing array": valid + ` []`,
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatalf("Load accepted %s configuration", name)
		}
	}
	okPath := filepath.Join(dir, "whitespace.json")
	if err := os.WriteFile(okPath, []byte(valid+"\n\t "), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(okPath); err != nil {
		t.Fatalf("Load rejected trailing whitespace: %v", err)
	}
}

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.Version != "v1" {
		t.Fatalf("version = %q", cfg.Version)
	}
	if cfg.Reconcile.MarginMiB != 512 {
		t.Fatalf("margin = %d", cfg.Reconcile.MarginMiB)
	}
	if cfg.Cluster.MemoryMiB != 24576 {
		t.Fatalf("memory = %d", cfg.Cluster.MemoryMiB)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config does not validate: %v", err)
	}
}

func TestValidateRejectsNonFiniteWeights(t *testing.T) {
	for _, weight := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		cfg := Default()
		cfg.Scoring.InterferenceWeight = weight
		if err := cfg.Validate(); err == nil {
			t.Fatalf("weight %v: expected a validation error", weight)
		}
	}
}

func TestLoadTopologyConfigIsOptionalAndStrict(t *testing.T) {
	dir := t.TempDir()
	base := `{"config_version":"v1","cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},"telemetry":{"max_age":"5s","sample_interval":"1s"},"reconcile":{"enabled":true,"margin_mib":256},"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}`
	without := filepath.Join(dir, "without.json")
	if err := os.WriteFile(without, []byte(base+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(without)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Topology != nil {
		t.Fatalf("default topology config = %+v, want nil", cfg.Topology)
	}
	with := filepath.Join(dir, "with.json")
	body := base + `,"topology":{"file":"topology.json","fragmentation_weight":2.5,"topology_weight":1}}`
	if err := os.WriteFile(with, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(with)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Topology == nil || cfg.Topology.File != "topology.json" || cfg.Topology.FragmentationWeight != 2.5 || cfg.Topology.TopologyWeight != 1 {
		t.Fatalf("topology config = %+v", cfg.Topology)
	}
	unknown := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknown, []byte(base+`,"topology":{"file":"topology.json","extra":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(unknown); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("unknown topology field error = %v", err)
	}
}

func TestValidateTopologyWeights(t *testing.T) {
	for _, tc := range []TopologyConfig{
		{FragmentationWeight: -1},
		{TopologyWeight: math.NaN()},
		{TopologyWeight: math.Inf(1)},
		{FragmentationWeight: math.Inf(1), TopologyWeight: 1},
	} {
		cfg := Default()
		topology := tc
		cfg.Topology = &topology
		if err := cfg.Validate(); err == nil {
			t.Fatalf("topology config %+v: expected validation error", tc)
		}
	}
	zero := Default()
	zero.Topology = &TopologyConfig{File: "topology.json"}
	if err := zero.Validate(); err != nil {
		t.Fatalf("zero topology weights rejected: %v", err)
	}
}

func TestValidateRejectsBadValues(t *testing.T) {
	cases := []Config{
		{Version: "v2", Telemetry: Default().Telemetry, Scoring: Default().Scoring},
		{Version: "v1", Telemetry: Default().Telemetry, Scoring: Default().Scoring, Reconcile: ReconcileConfig{MarginMiB: -1}},
		{Version: "v1", Telemetry: TelemetryConfig{MaxAge: -1, SampleInterval: 1}, Scoring: Default().Scoring},
		{Version: "v1", Telemetry: Default().Telemetry, Scoring: ScoringConfig{}},
		{Version: "v1", Telemetry: Default().Telemetry, Scoring: ScoringConfig{InterferenceWeight: math.NaN(), GapWeight: 1}},
		{Version: "v1", Telemetry: Default().Telemetry, Scoring: ScoringConfig{InterferenceWeight: math.Inf(1), GapWeight: 1}},
	}
	for i, cfg := range cases {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("case %d: expected a validation error", i)
		}
	}
}
