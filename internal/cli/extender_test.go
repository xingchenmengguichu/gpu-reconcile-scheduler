package cli

import (
	"bytes"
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
