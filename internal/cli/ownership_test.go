package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validCLIOwnershipManifest = `{"cards":[{"node":"node-a","card_id":"card-lease","uuid":"GPU-LEASE","pci_address":"0000:01:00.0","owner":"lease"}]}`

func TestCLIRejectsOwnershipWithRequestCards(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	manifest := filepath.Join(t.TempDir(), "ownership.json")
	if err := os.WriteFile(manifest, []byte(validCLIOwnershipManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args []string
	}{
		{name: "serve", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-ownership-file", manifest}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, want 2, stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "ownership-file") || !strings.Contains(stderr.String(), "allow-request-cards") {
				t.Fatalf("stderr = %q, want ownership/request-card rejection", stderr.String())
			}
		})
	}
}

func TestCLIRejectsMissingOrInvalidOwnershipFile(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	snapshot := filepath.Join(dir, "snapshot.json")
	invalid := filepath.Join(dir, "invalid-ownership.json")
	if err := os.WriteFile(invalid, []byte(`{"cards":[{"node":"node-a","card_id":"card-0","owner":"both"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	overlap := filepath.Join(dir, "overlap-ownership.json")
	if err := os.WriteFile(overlap, []byte(`{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra"},{"node":"node-a","card_id":"card-0","owner":"lease"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing-ownership.json")
	cases := []struct {
		name string
		args []string
	}{
		{name: "serve missing", args: []string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot, "-auth-config", validActiveCallersFile(t), "-ownership-file", missing}},
		{name: "serve invalid", args: []string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot, "-auth-config", validActiveCallersFile(t), "-ownership-file", invalid}},
		{name: "serve overlap", args: []string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot, "-auth-config", validActiveCallersFile(t), "-ownership-file", overlap}},
		{name: "extender missing", args: []string{"extender", "-ownership-file", missing}},
		{name: "extender invalid", args: []string{"extender", "-ownership-file", invalid}},
		{name: "extender overlap", args: []string{"extender", "-ownership-file", overlap}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 1 {
				t.Fatalf("code = %d, want 1, stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "ownership") {
				t.Fatalf("stderr = %q, want ownership error", stderr.String())
			}
		})
	}
}
