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
	want := filepath.Join(filepath.Dir(filepath.Dir(raw)), "leases.json")
	want = filepath.Clean(strings.TrimSuffix(raw, string(filepath.Separator)))
	if got := cleanCLIPath(raw); got != want {
		t.Fatalf("cleanCLIPath(%q) = %q, want %q", raw, got, want)
	}
}

func TestValidateAdmissionPaths(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	audit := filepath.Join(dir, "events.jsonl")
	unclean := func(parts ...string) string {
		return dir + string(filepath.Separator) + strings.Join(parts, string(filepath.Separator))
	}
	cases := []struct {
		name       string
		journal    string
		audit      string
		wantErr    bool
		wantSubstr string
	}{
		{name: "distinct paths", journal: journal, audit: audit},
		{name: "audit equals journal", journal: journal, audit: journal, wantErr: true, wantSubstr: "must not equal"},
		{name: "unclean audit equals journal", journal: journal, audit: unclean(".", "leases.json"), wantErr: true, wantSubstr: "must not equal"},
		{name: "audit equals journal lock", journal: journal, audit: journal + ".lock", wantErr: true, wantSubstr: "writer lock"},
		{name: "unclean audit equals journal lock", journal: journal, audit: unclean("sub", "..", "leases.json.lock"), wantErr: true, wantSubstr: "writer lock"},
		{name: "audit equals restore marker", journal: journal, audit: journal + ".restore-in-progress", wantErr: true, wantSubstr: "restore marker"},
		{name: "journal in audit segment namespace", journal: audit + ".1", audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "journal in compressed audit segment namespace", journal: audit + ".12.gz", audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "unclean journal in audit segment namespace", journal: unclean("sub", "..", "events.jsonl.1"), audit: audit, wantErr: true, wantSubstr: "rotated audit segment"},
		{name: "similar non-segment name", journal: audit + ".keep", audit: audit},
		{name: "empty audit log", journal: journal, audit: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAdmissionPaths(tc.journal, tc.audit)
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
