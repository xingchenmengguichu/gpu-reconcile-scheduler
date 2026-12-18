package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtenderRejectsInvalidAdminAuthFlags(t *testing.T) {
	t.Setenv("EXTENDER_ADMIN_TOKEN", "")
	t.Setenv("EXTENDER_ADMIN_INGEST_TOKEN", "")
	cases := []struct {
		name     string
		args     []string
		wantText string
	}{
		{
			name:     "auth config without admin addr",
			args:     []string{"extender", "-admin-auth-config", "identities.json"},
			wantText: "-admin-auth-config requires -admin-addr",
		},
		{
			name:     "admin addr without token or auth config",
			args:     []string{"extender", "-admin-addr", ":9091"},
			wantText: "-admin-auth-config",
		},
		{
			name:     "admin token without admin addr",
			args:     []string{"extender", "-admin-token", "secret"},
			wantText: "both -admin-addr and -admin-token are required together",
		},
		{
			name:     "ingest token without admin addr",
			args:     []string{"extender", "-admin-ingest-token", "ingest-secret"},
			wantText: "-admin-ingest-token requires -admin-addr",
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

func TestExtenderAdminAuthConfigStartupFailure(t *testing.T) {
	t.Setenv("EXTENDER_ADMIN_TOKEN", "")
	t.Setenv("EXTENDER_ADMIN_INGEST_TOKEN", "")
	dir := t.TempDir()

	t.Run("missing file", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		args := []string{
			"extender", "-addr=127.0.0.1:0", "-admin-addr=127.0.0.1:0",
			"-admin-auth-config", filepath.Join(dir, "missing.json"),
		}
		if code := Run(args, &stdout, &stderr); code != 1 {
			t.Fatalf("code = %d, stderr = %s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "admin auth config") {
			t.Fatalf("stderr = %q, want admin auth config error", stderr.String())
		}
	})

	t.Run("malformed file", func(t *testing.T) {
		const secret = "secret-2f8c"
		path := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(path, []byte(`{"identities":[{"name":"ops","role":"superuser","token":"`+secret+`"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		args := []string{
			"extender", "-addr=127.0.0.1:0", "-admin-addr=127.0.0.1:0",
			"-admin-auth-config", path,
		}
		if code := Run(args, &stdout, &stderr); code != 1 {
			t.Fatalf("code = %d, stderr = %s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "admin auth config") {
			t.Fatalf("stderr = %q, want admin auth config error", stderr.String())
		}
		if strings.Contains(stderr.String(), secret) {
			t.Fatalf("stderr leaked token: %q", stderr.String())
		}
	})
}
