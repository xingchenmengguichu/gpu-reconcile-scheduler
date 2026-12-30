package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeFreshnessFlagsValidation(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "negative declared max age",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-declared-max-age-millis", "-1"},
			want: "declared-max-age-millis",
		},
		{
			name: "zero max age on the active path",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-max-age", "0s", "-require-freshness"},
			want: "max-age must be > 0",
		},
		{
			name: "fresh activation with request cards",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-require-fresh-activation"},
			want: "require-fresh-activation",
		},
		{
			name: "allow no max age on the active path",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-max-age", "10s", "-allow-no-max-age"},
			want: "allow-no-max-age",
		},
		{
			name: "freshness disabled on the active path",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-require-freshness=false"},
			want: "-require-freshness=false is not supported on the active path",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s, want 2", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}

	// The retired override must not bypass the positive max-age requirement.
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"serve", "-journal", journal, "-allow-request-cards",
		"-max-age", "0s", "-require-freshness", "-allow-no-max-age",
	}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "max-age must be > 0") {
		t.Fatalf("allow-no-max-age code = %d, stderr = %q, want max-age rejection", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"serve", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("serve -h code = %d, stderr = %s", code, stderr.String())
	}
	for _, flagName := range []string{"-declared-max-age-millis", "-require-freshness", "-allow-no-max-age", "-require-fresh-activation"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Fatalf("serve -h missing %s: %s", flagName, stderr.String())
		}
	}
}

func TestServeRejectsRequestCardsOnActivePath(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"serve", "-journal", journal, "-allow-request-cards", "-auth-config", validActiveCallersFile(t)}, &stdout, &stderr); code != 2 {
		t.Fatalf("code = %d, stderr = %s, want 2", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "allow-request-cards") || !strings.Contains(stderr.String(), "active") {
		t.Fatalf("stderr = %q, want active-path rejection", stderr.String())
	}
}

func TestExtenderFreshnessFlagsValidation(t *testing.T) {
	t.Setenv("EXTENDER_ADMIN_TOKEN", "")
	t.Setenv("EXTENDER_ADMIN_INGEST_TOKEN", "")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "negative declared max age",
			args: []string{"extender", "-declared-max-age-millis", "-1"},
			want: "declared-max-age-millis",
		},
		{
			name: "zero max age on the active path",
			args: []string{"extender", "-max-age", "0s", "-require-freshness"},
			want: "max-age must be > 0",
		},
		{
			name: "gate disabled on the active path",
			args: []string{"extender", "-reconcile-enabled=false"},
			want: "reconcile-enabled=false",
		},
		{
			name: "allow no max age on the active path",
			args: []string{"extender", "-max-age", "10s", "-allow-no-max-age"},
			want: "allow-no-max-age",
		},
		{
			name: "freshness disabled on the active path",
			args: []string{"extender", "-require-freshness=false"},
			want: "-require-freshness=false is not supported on the active path",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s, want 2", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}

	// The retired override must not bypass the positive max-age requirement.
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"extender", "-max-age", "0s", "-require-freshness", "-allow-no-max-age",
		"-declared-max-age-millis", "2000",
		"-interference-weight", "0", "-gap-weight", "0", "-packing-weight", "0",
	}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "max-age must be > 0") {
		t.Fatalf("allow-no-max-age code = %d, stderr = %q, want max-age rejection", code, stderr.String())
	}

	// A config file with require_freshness and zero max_age fails config.Load.
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	body := `{"config_version":"v1","cluster":{"nodes":1,"cards_per_node":2,"memory_mib":8192,"slice_count":4},"telemetry":{"max_age":"0s","sample_interval":"1s"},"reconcile":{"enabled":true,"margin_mib":256,"require_freshness":true},"scoring":{"interference_weight":2,"gap_weight":1,"packing_weight":0.5}}`
	if err := os.WriteFile(bad, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"extender", "-config", bad}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "require_freshness") {
		t.Fatalf("bad freshness config code = %d, stderr = %q, want require_freshness", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"extender", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("extender -h code = %d, stderr = %s", code, stderr.String())
	}
	for _, flagName := range []string{"-declared-max-age-millis", "-require-freshness", "-allow-no-max-age"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Fatalf("extender -h missing %s: %s", flagName, stderr.String())
		}
	}
}
