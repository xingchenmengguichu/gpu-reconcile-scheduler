package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtenderRejectsInvalidScoringFlags(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantText string
	}{
		{
			name:     "negative interference weight",
			args:     []string{"extender", "-interference-weight", "-1"},
			wantText: "must be finite and >= 0",
		},
		{
			name:     "zero total",
			args:     []string{"extender", "-interference-weight", "0", "-gap-weight", "0", "-packing-weight", "0"},
			wantText: "at least one scoring weight",
		},
		{
			name:     "non-finite weight",
			args:     []string{"extender", "-gap-weight", "NaN"},
			wantText: "must be finite and >= 0",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantText)
			}
		})
	}
}

func TestExtenderRejectsInvalidAdminTLSFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "cert without key", args: []string{"extender", "-admin-addr", ":9091", "-admin-token", "secret", "-admin-tls-cert", "cert.pem"}},
		{name: "key without cert", args: []string{"extender", "-admin-addr", ":9091", "-admin-token", "secret", "-admin-tls-key", "key.pem"}},
		{name: "tls without admin addr", args: []string{"extender", "-admin-tls-cert", "cert.pem", "-admin-tls-key", "key.pem"}},
		{name: "ingest token without admin addr", args: []string{"extender", "-admin-ingest-token", "ingest-secret"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
		})
	}
}

func TestExtenderRejectsInvalidAdminClientCAFlags(t *testing.T) {
	t.Setenv("EXTENDER_ADMIN_TOKEN", "")
	t.Setenv("EXTENDER_ADMIN_INGEST_TOKEN", "")
	cases := []struct {
		name     string
		args     []string
		wantText string
	}{
		{
			name:     "client CA without admin addr",
			args:     []string{"extender", "-admin-client-ca", "ca.pem"},
			wantText: "-admin-client-ca requires -admin-addr",
		},
		{
			name:     "client CA without admin TLS",
			args:     []string{"extender", "-admin-addr", ":9091", "-admin-token", "secret", "-admin-client-ca", "ca.pem"},
			wantText: "-admin-client-ca requires -admin-tls-cert and -admin-tls-key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantText)
			}
		})
	}
}

func TestExtenderRejectsInvalidLeaseFlags(t *testing.T) {
	t.Setenv("EXTENDER_ADMIN_TOKEN", "")
	t.Setenv("EXTENDER_ADMIN_INGEST_TOKEN", "")
	t.Setenv("ADMISSION_LEASE_TOKEN", "")
	cases := []struct {
		name     string
		args     []string
		wantText string
	}{
		{
			name:     "require lease without admission url",
			args:     []string{"extender", "-require-lease"},
			wantText: "-require-lease requires -lease-admission-url",
		},
		{
			name:     "require lease without token env value",
			args:     []string{"extender", "-require-lease", "-lease-admission-url", "http://127.0.0.1:8080"},
			wantText: "ADMISSION_LEASE_TOKEN",
		},
		{
			name:     "require lease with custom empty token env",
			args:     []string{"extender", "-require-lease", "-lease-admission-url", "http://127.0.0.1:8080", "-lease-token-env", "CUSTOM_LEASE_TOKEN"},
			wantText: "CUSTOM_LEASE_TOKEN",
		},
		{
			name:     "require lease with empty token env name",
			args:     []string{"extender", "-require-lease", "-lease-admission-url", "http://127.0.0.1:8080", "-lease-token-env", ""},
			wantText: "-require-lease requires -lease-token-env",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s, want 2", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantText) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantText)
			}
		})
	}

	t.Setenv("ADMISSION_LEASE_TOKEN", "lease-token")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"extender", "-require-lease", "-lease-admission-url", "not-a-url", "-declared-max-age-millis=1000"}, &stdout, &stderr); code != 1 {
		t.Fatalf("invalid lease admission URL code = %d, stderr = %s, want 1", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "lease admission client") {
		t.Fatalf("stderr = %q, want lease admission client error", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"extender", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("extender -h code = %d, stderr = %s", code, stderr.String())
	}
	for _, flagName := range []string{"-lease-admission-url", "-lease-token-env", "-require-lease"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Fatalf("extender -h missing %s: %s", flagName, stderr.String())
		}
	}
}

func TestExtenderRuntimeConfigFileStartupFailure(t *testing.T) {
	t.Setenv("EXTENDER_ADMIN_TOKEN", "")
	t.Setenv("EXTENDER_ADMIN_INGEST_TOKEN", "")
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":1`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"extender", "-addr", "127.0.0.1:0", "-runtime-config-file", path}, &stdout, &stderr); code != 1 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "runtime config file") {
		t.Fatalf("stderr = %q, want runtime config file error", stderr.String())
	}
}
