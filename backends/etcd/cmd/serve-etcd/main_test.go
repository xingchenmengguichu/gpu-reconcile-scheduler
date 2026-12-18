package main

import (
	"bytes"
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
		{"negative rate limit", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=-1", "-rate-limit-burst=1"}, "rate-limit"},
		{"nan rate limit", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=NaN", "-rate-limit-burst=1"}, "rate-limit"},
		{"zero rate limit burst", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=1"}, "burst"},
		{"negative rate limit burst", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-burst=-1"}, "burst"},
		{"rate limit without auth", []string{"-etcd-endpoints=http://127.0.0.1:2379", "-etcd-prefix=test", "-allow-request-cards", "-rate-limit-per-second=1", "-rate-limit-burst=1"}, "rate-limit"},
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
	for _, flagName := range []string{"-rate-limit-per-second", "-rate-limit-burst"} {
		if !strings.Contains(stderr.String(), flagName) {
			t.Fatalf("serve-etcd -h missing %s: %s", flagName, stderr.String())
		}
	}
}
