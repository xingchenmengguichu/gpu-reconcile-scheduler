package config

import (
	"testing"
)

func TestLoadSliceAccountingConfigOptIn(t *testing.T) {
	if Default().Reconcile.RequireSliceAccounting {
		t.Fatal("default require_slice_accounting changed")
	}
	path := writeConfigFile(t, `{
		"config_version":"v1",
		"cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},
		"telemetry":{"max_age":"5s","sample_interval":"1s"},
		"reconcile":{"enabled":true,"margin_mib":256,"require_slice_accounting":true},
		"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}
	}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Reconcile.RequireSliceAccounting {
		t.Fatalf("reconcile config = %+v, want require_slice_accounting", cfg.Reconcile)
	}
}
