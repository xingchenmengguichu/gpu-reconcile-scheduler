package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRejectsInvalidFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing endpoints", []string{"-etcd-prefix=test", "-allow-request-cards"}, "etcd-endpoints"},
		{"missing prefix", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-allow-request-cards"}, "etcd-prefix"},
		{"missing cards", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test"}, "telemetry-snapshot"},
		{"etcd cert without key", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-etcd-cert=client.crt"}, "etcd-cert"},
		{"negative margin", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-margin-mib=-1"}, "margin"},
		{"request cards with ownership", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-ownership-file=ownership.json"}, "ownership-file"},
		{"negative rate limit", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=-1", "-rate-limit-burst=1"}, "rate-limit"},
		{"nan rate limit", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=NaN", "-rate-limit-burst=1"}, "rate-limit"},
		{"zero rate limit burst", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=1"}, "burst"},
		{"negative rate limit burst", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-burst=-1"}, "burst"},
		{"rate limit without auth", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=1", "-rate-limit-burst=1"}, "rate-limit"},
		{"negative declared max age", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-declared-max-age-millis=-1"}, "declared-max-age-millis"},
		{"strict freshness without max age", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-require-freshness=true", "-max-age=0"}, "require-freshness"},
		{"fresh activation with request cards", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-require-fresh-activation=true"}, "require-fresh-activation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := run(tc.args, &stderr); code != 2 {
				t.Fatalf("run exit code = %d, want 2 (stderr: %s)", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
}

func TestRunHelpExitsZero(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"-h"}, &stderr); code != 0 {
		t.Fatalf("run -h exit code = %d, want 0", code)
	}
	for _, flagName := range []string{
		"-rate-limit-per-second", "-rate-limit-burst", "-declared-max-age-millis",
		"-require-freshness", "-allow-no-max-age", "-require-fresh-activation",
		"-require-activation-window", "-require-terminal-evidence", "-require-slice-accounting",
	} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Fatalf("serve-etcd -h missing %s: %s", flagName, stderr.String())
		}
	}
}

func TestRunRejectsMissingOrInvalidOwnershipFile(t *testing.T) {
	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid-ownership.json")
	if err := os.WriteFile(invalid, []byte(`{"cards":[{"node":"node-a","card_id":"card-0","owner":"both"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	overlap := filepath.Join(dir, "overlap-ownership.json")
	if err := os.WriteFile(overlap, []byte(`{"cards":[{"node":"node-a","card_id":"card-0","owner":"dra"},{"node":"node-a","card_id":"card-0","owner":"lease"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{
		"-etcd-endpoints=http://127.0.0.1:2379",
		"-etcd-prefix=test",
		"-telemetry-snapshot=snapshot.json",
	}
	cases := []struct {
		name string
		path string
	}{
		{"missing", filepath.Join(dir, "missing.json")},
		{"invalid", invalid},
		{"overlap", overlap},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			args := append(append([]string(nil), base...), "-ownership-file="+tc.path)
			if code := run(args, &stderr); code != 1 {
				t.Fatalf("run exit code = %d, want 1 (stderr: %s)", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "ownership") {
				t.Fatalf("stderr = %q, want ownership error", stderr.String())
			}
		})
	}
}
