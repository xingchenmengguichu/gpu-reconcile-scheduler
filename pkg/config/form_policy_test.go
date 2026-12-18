package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigFormPolicyOptionalAndStrict(t *testing.T) {
	cfg := Default()
	if cfg.FormPolicy != "" {
		t.Fatalf("default form policy = %q, want empty", cfg.FormPolicy)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config validate: %v", err)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "form_policy") {
		t.Fatalf("default JSON should omit form_policy: %s", data)
	}

	base := `{"config_version":"v1","cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},"telemetry":{"max_age":"5s","sample_interval":"1s"},"reconcile":{"enabled":true,"margin_mib":256},"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}`
	dir := t.TempDir()
	for _, policy := range []string{"legacy", "strict"} {
		path := filepath.Join(dir, policy+".json")
		if err := os.WriteFile(path, []byte(base+`,"form_policy":"`+policy+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(path)
		if err != nil {
			t.Fatalf("load %s: %v", policy, err)
		}
		if string(loaded.FormPolicy) != policy {
			t.Fatalf("loaded form policy = %q, want %q", loaded.FormPolicy, policy)
		}
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(base+`,"form_policy":"bogus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "form_policy") {
		t.Fatalf("invalid form_policy load err = %v", err)
	}

	invalid := Default()
	invalid.FormPolicy = "bogus"
	if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "form_policy") {
		t.Fatalf("invalid form_policy validate err = %v", err)
	}
}
