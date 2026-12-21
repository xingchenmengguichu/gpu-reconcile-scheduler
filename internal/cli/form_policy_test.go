package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIRejectsInvalidFormPolicyFlags(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	cases := []struct {
		name string
		args []string
	}{
		{name: "extender flag", args: []string{"extender", "-form-policy", "bogus"}},
		{name: "serve flag", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-form-policy", "bogus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "form-policy") || !strings.Contains(stderr.String(), "form policy") {
				t.Fatalf("stderr = %q, want form policy validation error", stderr.String())
			}
		})
	}
}

func TestCLIConfigFormPolicyValidation(t *testing.T) {
	dir := t.TempDir()
	base := `{"config_version":"v1","cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},"telemetry":{"max_age":"5s","sample_interval":"1s"},"reconcile":{"enabled":true,"margin_mib":256},"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}`
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(base+`,"form_policy":"bogus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"extender", "-config", bad}, &stdout, &stderr); code != 1 {
		t.Fatalf("invalid config code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "form_policy") {
		t.Fatalf("invalid config stderr = %q, want form_policy", stderr.String())
	}

	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(base+`,"form_policy":"strict"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"config", "validate", "-config", good}, &stdout, &stderr); code != 0 {
		t.Fatalf("valid config code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"form_policy": "strict"`) {
		t.Fatalf("valid config output = %q, want form_policy strict", stdout.String())
	}
}
