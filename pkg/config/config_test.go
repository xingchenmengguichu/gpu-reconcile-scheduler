package config

import "testing"

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.Version != "v1alpha1" {
		t.Fatalf("version = %q", cfg.Version)
	}
	if cfg.Reconcile.MarginMiB != 512 {
		t.Fatalf("margin = %d", cfg.Reconcile.MarginMiB)
	}
	if cfg.FeatureGates["gang_preemption"] {
		t.Fatal("gang_preemption must default to false")
	}
	if cfg.Cluster.MemoryMiB != 24576 {
		t.Fatalf("memory = %d", cfg.Cluster.MemoryMiB)
	}
}
