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
}
