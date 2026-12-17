package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanCLIPath(t *testing.T) {
	if got := cleanCLIPath(""); got != "" {
		t.Fatalf("cleanCLIPath(empty) = %q, want empty", got)
	}
	raw := filepath.Join(t.TempDir(), "sub", "..", "leases.json") + string(filepath.Separator)
	want := filepath.Clean(strings.TrimSuffix(raw, string(filepath.Separator)))
	if got := cleanCLIPath(raw); got != want {
		t.Fatalf("cleanCLIPath(%q) = %q, want %q", raw, got, want)
	}
}

func TestValidateAdmissionPaths(t *testing.T) {
	dir := t.TempDir()
	snapDir := filepath.Join(dir, "snaps")
	journal := filepath.Join(dir, "leases.json")
	audit := filepath.Join(dir, "events.jsonl")
	snapshot := filepath.Join(dir, "snapshot.json")
	authConfig := filepath.Join(dir, "callers.json")
	tlsCert := filepath.Join(dir, "tls.crt")
	tlsKey := filepath.Join(dir, "tls.key")
	unclean := func(parts ...string) string {
		return dir + string(filepath.Separator) + strings.Join(parts, string(filepath.Separator))
	}
	cases := []struct {
		name        string
		journal     string
		audit       string
		snapshot    string
		snapshotDir string
		authConfig  string
		tlsCert     string
		tlsKey      string
		wantErr     bool
		wantSubstr  string
	}{
		{name: "distinct paths", journal: journal, audit: audit, snapshot: snapshot, authConfig: authConfig, tlsCert: tlsCert, tlsKey: tlsKey},
		{name: "distinct directory and files", journal: journal, snapshotDir: snapDir, authConfig: authConfig},
		{name: "audit equals journal", journal: journal, audit: journal, wantErr: true, wantSubstr: "must not refer to the same path"},
		{name: "unclean audit equals journal", journal: journal, audit: unclean(".", "leases.json"), wantErr: true, wantSubstr: "must not refer to the same path"},
		{name: "audit equals journal lock", journal: journal, audit: journal + ".lock", wantErr: true, wantSubstr: "writer lock"},
		{name: "unclean audit equals journal lock", journal: journal, audit: unclean("sub", "..", "leases.json.lock"), wantErr: true, wantSubstr: "writer lock"},
		{name: "audit equals restore marker", journal: journal, audit: journal + ".restore-in-progress", wantErr: true, wantSubstr: "restore marker"},
		{name: "snapshot equals journal", journal: journal, snapshot: journal, wantErr: true, wantSubstr: "must not refer to the same path"},
		{name: "snapshot equals audit", audit: audit, snapshot: audit, wantErr: true, wantSubstr: "must not refer to the same path"},
		{name: "auth config equals journal", journal: journal, authConfig: journal, wantErr: true, wantSubstr: "must not refer to the same path"},
		{name: "auth config equals journal lock", journal: journal, authConfig: journal + ".lock", wantErr: true, wantSubstr: "writer lock"},
		{name: "tls cert equals journal", journal: journal, tlsCert: journal, tlsKey: tlsKey, wantErr: true, wantSubstr: "must not refer to the same path"},
		{name: "tls cert equals key", tlsCert: tlsCert, tlsKey: tlsCert, wantErr: true, wantSubstr: "must not refer to the same path"},
		{name: "snapshot equals journal lock", journal: journal, snapshot: journal + ".lock", wantErr: true, wantSubstr: "writer lock"},
		{name: "journal in audit segment namespace", journal: audit + ".1", audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "journal in compressed audit segment namespace", journal: audit + ".12.gz", audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "unclean journal in audit segment namespace", journal: unclean("sub", "..", "events.jsonl.1"), audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "snapshot in audit segment namespace", snapshot: audit + ".1", audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "auth config in audit segment namespace", authConfig: audit + ".2.gz", audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "snapshot directory contains journal json", journal: filepath.Join(snapDir, "leases.json"), snapshotDir: snapDir, wantErr: true, wantSubstr: "telemetry snapshot inside"},
		{name: "snapshot directory contains auth config json", authConfig: filepath.Join(snapDir, "callers.json"), snapshotDir: snapDir, wantErr: true, wantSubstr: "telemetry snapshot inside"},
		{name: "snapshot directory contains audit log json", audit: filepath.Join(snapDir, "events.json"), snapshotDir: snapDir, wantErr: true, wantSubstr: "telemetry snapshot inside"},
		{name: "snapshot directory ignores non-json sibling", journal: journal, snapshotDir: snapDir, authConfig: filepath.Join(snapDir, "callers.backup")},
		{name: "similar non-segment name", journal: audit + ".keep", audit: audit},
		{name: "empty audit log", journal: journal, audit: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAdmissionPaths(tc.journal, tc.audit, tc.snapshot, tc.snapshotDir, tc.authConfig, tc.tlsCert, tc.tlsKey)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), tc.wantSubstr) {
					t.Fatalf("error = %v, want substring %q", err, tc.wantSubstr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
