package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfigFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadFreshnessConfigOptIn(t *testing.T) {
	defaults := Default()
	if defaults.Reconcile.DeclaredMaxAgeMillis != 0 || defaults.Reconcile.RequireFreshness || defaults.Reconcile.AllowNoMaxAge {
		t.Fatalf("default reconcile freshness fields changed: %+v", defaults.Reconcile)
	}
	path := writeConfigFile(t, `{
		"config_version":"v1",
		"cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},
		"telemetry":{"max_age":"5s","sample_interval":"1s"},
		"reconcile":{"enabled":true,"margin_mib":256,"declared_max_age_millis":2000,"require_freshness":true,"allow_no_max_age":false},
		"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}
	}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Reconcile.DeclaredMaxAgeMillis != 2000 || !cfg.Reconcile.RequireFreshness || cfg.Reconcile.AllowNoMaxAge {
		t.Fatalf("reconcile config = %+v", cfg.Reconcile)
	}
}

func TestValidateFreshnessConfigRejectsBadValues(t *testing.T) {
	base := Default()
	cases := map[string]func(*Config){
		"negative declared max age": func(c *Config) { c.Reconcile.DeclaredMaxAgeMillis = -1 },
		"strict freshness with zero max age": func(c *Config) {
			c.Telemetry.MaxAge = 0
			c.Reconcile.RequireFreshness = true
		},
		"strict freshness with negative max age": func(c *Config) {
			c.Telemetry.MaxAge = -1
			c.Reconcile.RequireFreshness = true
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := base
			mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("config %+v accepted invalid freshness values", cfg)
			}
		})
	}

	allowZero := base
	allowZero.Telemetry.MaxAge = 0
	allowZero.Reconcile.RequireFreshness = true
	allowZero.Reconcile.AllowNoMaxAge = true
	if err := allowZero.Validate(); err != nil {
		t.Fatalf("AllowNoMaxAge override rejected: %v", err)
	}

	zero := base
	zero.Telemetry.MaxAge = 0
	if err := zero.Validate(); err != nil {
		t.Fatalf("legacy zero max_age rejected: %v", err)
	}
}

func TestLoadFreshnessConfigStrictJSON(t *testing.T) {
	path := writeConfigFile(t, `{
		"config_version":"v1",
		"cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},
		"telemetry":{"max_age":"5s","sample_interval":"1s"},
		"reconcile":{"enabled":true,"margin_mib":256,"declared_max_age_millis":2000,"unknown":true},
		"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}
	}`)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("unknown reconcile field error = %v", err)
	}

	bad := writeConfigFile(t, `{
		"config_version":"v1",
		"cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},
		"telemetry":{"max_age":"0s","sample_interval":"1s"},
		"reconcile":{"enabled":true,"margin_mib":256,"require_freshness":true},
		"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}
	}`)
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "require_freshness") {
		t.Fatalf("strict zero max_age config error = %v", err)
	}
}
