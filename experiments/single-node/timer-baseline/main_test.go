package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRunValidatesFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "missing journal and snapshot",
			args: nil,
			want: "-journal and -telemetry-snapshot are required",
		},
		{
			name: "missing snapshot",
			args: []string{"-journal", "leases.json"},
			want: "-journal and -telemetry-snapshot are required",
		},
		{
			name: "missing journal",
			args: []string{"-telemetry-snapshot", "snapshot.json"},
			want: "-journal and -telemetry-snapshot are required",
		},
		{
			name: "negative margin",
			args: []string{"-journal", "leases.json", "-telemetry-snapshot", "snapshot.json", "-margin-mib", "-1"},
			want: "invalid duration or margin flag",
		},
		{
			name: "zero max age",
			args: []string{"-journal", "leases.json", "-telemetry-snapshot", "snapshot.json", "-max-age", "0s"},
			want: "invalid duration or margin flag",
		},
		{
			name: "negative idle after",
			args: []string{"-journal", "leases.json", "-telemetry-snapshot", "snapshot.json", "-idle-after", "-1s"},
			want: "invalid duration or margin flag",
		},
		{
			name: "zero interval",
			args: []string{"-journal", "leases.json", "-telemetry-snapshot", "snapshot.json", "-interval", "0s"},
			want: "invalid duration or margin flag",
		},
		{
			name: "negative operation timeout",
			args: []string{"-journal", "leases.json", "-telemetry-snapshot", "snapshot.json", "-operation-timeout", "-1s"},
			want: "invalid duration or margin flag",
		},
		{
			name: "invalid duration syntax",
			args: []string{"-journal", "leases.json", "-telemetry-snapshot", "snapshot.json", "-max-age", "not-a-duration"},
			want: "invalid value",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := run(tc.args)
			if err == nil {
				t.Fatal("run succeeded, want validation error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestRunReturnsPolicyPersistError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory write permissions are not enforced on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write permissions")
	}
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	if err := os.WriteFile(journal, []byte(`{"version":1,"require_terminal_evidence":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Errorf("restore directory permissions: %v", err)
		}
	})
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(dir, "snapshot.json")
	err := run([]string{"-journal", journal, "-telemetry-snapshot", snapshot})
	if err == nil {
		t.Fatal("run succeeded with an unwritable journal directory")
	}
	if !strings.Contains(err.Error(), "set terminal evidence policy") {
		t.Fatalf("run error = %q, want policy persistence failure", err)
	}
}
