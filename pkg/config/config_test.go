package config

import "testing"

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

func TestValidateRejectsBadValues(t *testing.T) {
	cases := []Config{
		{Version: "v2", Telemetry: Default().Telemetry, Scoring: Default().Scoring},
		{Version: "v1", Telemetry: Default().Telemetry, Scoring: Default().Scoring, Reconcile: ReconcileConfig{MarginMiB: -1}},
		{Version: "v1", Telemetry: TelemetryConfig{MaxAge: -1, SampleInterval: 1}, Scoring: Default().Scoring},
		{Version: "v1", Telemetry: Default().Telemetry, Scoring: ScoringConfig{}},
	}
	for i, cfg := range cases {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("case %d: expected a validation error", i)
		}
	}
}
