package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestTelemetryCollectValidatesPushBeforeWritingOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "gpu.csv")
	if err := os.WriteFile(input, []byte("0, 8188, 1234, 6954\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	badCA := filepath.Join(dir, "bad-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args []string
	}{
		{"invalid url", []string{"-push-url", "ftp://example.test"}},
		{"mismatched node", []string{"-push-url", "http://example.test/admin/telemetry?node=node-1"}},
		{"zero timeout", []string{"-push-url", "http://example.test", "-push-timeout", "0s"}},
		{"missing node", []string{"-node", "", "-push-url", "http://example.test"}},
		{"missing node without push", []string{"-node", ""}},
		{"http with ca", []string{"-push-url", "http://example.test", "-push-ca", badCA}},
		{"bad ca", []string{"-push-url", "https://example.test", "-push-ca", badCA}},
		{"missing ca", []string{"-push-url", "https://example.test", "-push-ca", filepath.Join(dir, "missing.pem")}},
		{"zero slice count", []string{"-slice-count", "0"}},
		{"negative slice count", []string{"-slice-count", "-1"}},
		{"unknown form", []string{"-form", "bogus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "snapshot.json")
			args := []string{"collect", "-input", input, "-output", output, "-node", "node-0"}
			args = append(args, tc.args...)
			var stdout, stderr bytes.Buffer
			if code := runTelemetry(args, &stdout, &stderr); code == 0 {
				t.Fatalf("runTelemetry accepted %s: stdout=%s stderr=%s", tc.name, stdout.String(), stderr.String())
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("invalid push options wrote output snapshot: %v", err)
			}
		})
	}
}
