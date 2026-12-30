package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeActiveCallersFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "callers.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func validActiveCallersFile(t *testing.T) string {
	t.Helper()
	return writeActiveCallersFile(t, `{"callers":[{"name":"owner","token":"owner-token"},{"name":"observer","token":"observer-token","evidence_observer":true}]}`)
}

func TestServeRejectsInvalidFlags(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	cases := []struct {
		name string
		args []string
	}{
		{name: "missing journal", args: []string{"serve"}},
		{name: "negative margin", args: []string{"serve", "-journal", journal, "-margin-mib", "-1"}},
		{name: "negative max age", args: []string{"serve", "-journal", journal, "-max-age", "-1s"}},
		{name: "negative idle after", args: []string{"serve", "-journal", journal, "-idle-after", "-1s"}},
		{name: "negative retention", args: []string{"serve", "-journal", journal, "-retention", "-1s"}},
		{name: "sub-millisecond retention", args: []string{"serve", "-journal", journal, "-retention", "1ns"}},
		{name: "zero interval", args: []string{"serve", "-journal", journal, "-interval", "0s"}},
		{name: "missing card source", args: []string{"serve", "-journal", journal}},
		{name: "both snapshot sources", args: []string{"serve", "-journal", journal, "-telemetry-snapshot", "a.json", "-telemetry-dir", "dir"}},
		{name: "request cards with snapshot", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-telemetry-snapshot", "a.json"}},
		{name: "missing TLS key", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-tls-cert", "cert.pem"}},
		{name: "auth token and config", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-auth-token", "secret", "-auth-config", "callers.json"}},
		{name: "negative audit max bytes", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-max-bytes", "-1"}},
		{name: "negative audit backups", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-backups", "-1"}},
		{name: "audit rotation without log", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-max-bytes", "1024"}},
		{name: "audit rotation without backups", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", filepath.Join(t.TempDir(), "events.jsonl"), "-audit-max-bytes", "1024", "-audit-backups", "0"}},
		{name: "audit compress without rotation", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", filepath.Join(t.TempDir(), "events.jsonl"), "-audit-compress"}},
		{name: "audit compress without log", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-max-bytes", "1024", "-audit-compress"}},
		{name: "gzip audit log path", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", filepath.Join(t.TempDir(), "events.gz")}},
		{name: "uppercase gzip audit log path", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", filepath.Join(t.TempDir(), "events.GZ")}},
		{name: "negative rate limit per second", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "-1", "-rate-limit-burst", "1"}},
		{name: "nan rate limit per second", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "NaN", "-rate-limit-burst", "1"}},
		{name: "infinite rate limit per second", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "Inf", "-rate-limit-burst", "1"}},
		{name: "oversized rate limit per second", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "1000000001", "-rate-limit-burst", "1"}},
		{name: "zero rate limit burst", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "1"}},
		{name: "negative rate limit burst", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-burst", "-1"}},
		{name: "negative max live leases per card", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-max-live-leases-per-card", "-1"}},
		{name: "rate limit without auth", args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "1", "-rate-limit-burst", "1"}},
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

func TestServeRateLimitFlagValidation(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "negative per second",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "-1", "-rate-limit-burst", "1"},
			want: "rate-limit",
		},
		{
			name: "zero burst",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "1"},
			want: "burst",
		},
		{
			name: "missing authentication",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "1", "-rate-limit-burst", "1"},
			want: "auth-config",
		},
		{
			name: "nan per second",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-rate-limit-per-second", "NaN", "-rate-limit-burst", "1"},
			want: "rate-limit",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"serve", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("serve -h exit code = %d, stderr = %s", code, stderr.String())
	}
	for _, flagName := range []string{"-rate-limit-per-second", "-rate-limit-burst"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Fatalf("serve -h missing %s: %s", flagName, stderr.String())
		}
	}

	corrupt := filepath.Join(t.TempDir(), "leases.json")
	if err := os.WriteFile(corrupt, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{
		"serve", "-journal", corrupt, "-telemetry-snapshot", filepath.Join(t.TempDir(), "snapshot.json"),
		"-auth-config", validActiveCallersFile(t), "-rate-limit-per-second", "1", "-rate-limit-burst", "1",
	}, &stdout, &stderr); code != 1 {
		t.Fatalf("valid rate limit flags did not reach journal open: code = %d, stderr = %s", code, stderr.String())
	}
}

func TestServeEvidenceMaxAgeFlagValidation(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	snapshot := filepath.Join(t.TempDir(), "snapshot.json")
	authConfig := validActiveCallersFile(t)
	for _, value := range []string{"0s", "-1s", "1ns"} {
		t.Run(value, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run([]string{
				"serve", "-journal", journal, "-telemetry-snapshot", snapshot,
				"-auth-config", authConfig, "-evidence-max-age", value,
			}, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "-evidence-max-age") {
				t.Fatalf("stderr = %q, want -evidence-max-age error", stderr.String())
			}
		})
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"serve", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("serve -h exit code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "-evidence-max-age") {
		t.Fatalf("serve -h missing -evidence-max-age: %s", stderr.String())
	}

	corrupt := filepath.Join(t.TempDir(), "leases.json")
	if err := os.WriteFile(corrupt, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{
		"serve", "-journal", corrupt, "-telemetry-snapshot", snapshot,
		"-auth-config", authConfig, "-evidence-max-age", "30s",
	}, &stdout, &stderr); code != 1 {
		t.Fatalf("positive evidence max age did not reach journal open: code = %d, stderr = %s", code, stderr.String())
	}
}

func TestServeRejectsAdmissionPathCollisions(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	audit := filepath.Join(dir, "events.jsonl")
	sep := string(filepath.Separator)
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "audit equals journal",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", journal},
		},
		{
			name: "unclean audit equals journal",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", dir + sep + "." + sep + "leases.json"},
		},
		{
			name: "audit equals journal lock",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", journal + ".lock"},
		},
		{
			name: "audit equals restore marker",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-audit-log", journal + ".restore-in-progress"},
		},
		{
			name: "journal is audit segment",
			args: []string{"serve", "-journal", audit + ".1", "-allow-request-cards", "-audit-log", audit},
		},
		{
			name: "journal is compressed audit segment",
			args: []string{"serve", "-journal", audit + ".12.gz", "-allow-request-cards", "-audit-log", audit},
		},
		{
			name: "unclean journal is audit segment",
			args: []string{"serve", "-journal", dir + sep + "sub" + sep + ".." + sep + "events.jsonl.1", "-allow-request-cards", "-audit-log", audit},
		},
		{
			name: "snapshot equals journal",
			args: []string{"serve", "-journal", journal, "-telemetry-snapshot", journal},
		},
		{
			name: "snapshot equals audit log",
			args: []string{"serve", "-journal", journal, "-telemetry-snapshot", audit, "-audit-log", audit},
		},
		{
			name: "auth config equals journal",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-auth-config", journal},
		},
		{
			name: "tls cert equals journal",
			args: []string{"serve", "-journal", journal, "-allow-request-cards", "-tls-cert", journal, "-tls-key", filepath.Join(dir, "tls.key")},
		},
		{
			name: "snapshot in audit segment namespace",
			args: []string{"serve", "-journal", journal, "-telemetry-snapshot", audit + ".1", "-audit-log", audit},
		},
		{
			name: "telemetry dir contains journal json",
			args: []string{"serve", "-journal", filepath.Join(dir, "snaps", "leases.json"), "-telemetry-dir", filepath.Join(dir, "snaps")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
			if !bytes.Contains(stderr.Bytes(), []byte("serve:")) {
				t.Fatalf("stderr missing serve prefix: %s", stderr.String())
			}
		})
	}
}

func TestServeRejectsCorruptJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	snapshot := filepath.Join(t.TempDir(), "snapshot.json")
	if code := Run([]string{"serve", "-journal", path, "-telemetry-snapshot", snapshot, "-auth-config", validActiveCallersFile(t)}, &stdout, &stderr); code != 1 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
}

func TestServeRejectsCorruptCallerConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "callers.json")
	if err := os.WriteFile(path, []byte(`{"callers":`), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(dir, "leases.json")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"serve", "-journal", journal, "-allow-request-cards", "-auth-config", path}, &stdout, &stderr); code != 1 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
}

func TestServeRejectsCorruptAuditLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(dir, "leases.json")
	snapshot := filepath.Join(dir, "snapshot.json")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot, "-auth-config", validActiveCallersFile(t), "-audit-log", path}, &stdout, &stderr); code != 1 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
}

func TestServeRejectsClientCAWithoutTLS(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "leases.json")
	cases := [][]string{
		{"serve", "-journal", journal, "-allow-request-cards", "-client-ca", "ca.pem"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v code = %d, stderr = %s", args, code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "-client-ca requires -tls-cert and -tls-key") {
			t.Fatalf("stderr = %q, want client-ca requirement", stderr.String())
		}
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"serve", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("serve -h exit code = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "-client-ca") {
		t.Fatalf("serve -h missing -client-ca: %s", stderr.String())
	}
}

func TestServeRequiresNamedActiveCallers(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	snapshot := filepath.Join(dir, "snapshot.json")
	ownerOnly := writeActiveCallersFile(t, `{"callers":[{"name":"owner","token":"owner-token"}]}`)
	observerOnly := writeActiveCallersFile(t, `{"callers":[{"name":"observer","token":"observer-token","evidence_observer":true}]}`)
	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{
			name: "open mode",
			args: []string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot},
			code: 2, want: "auth-config is required",
		},
		{
			name: "shared bearer token",
			args: []string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot, "-auth-token", "secret"},
			code: 2, want: "-auth-token is not accepted",
		},
		{
			name: "missing observer",
			args: []string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot, "-auth-config", ownerOnly},
			code: 1, want: "evidence_observer",
		},
		{
			name: "missing creator",
			args: []string{"serve", "-journal", journal, "-telemetry-snapshot", snapshot, "-auth-config", observerOnly},
			code: 1, want: "creator",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tc.args, &stdout, &stderr); code != tc.code {
				t.Fatalf("code = %d, want %d, stderr = %s", code, tc.code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
}
