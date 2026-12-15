package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cleanAuditFixture = `{
  "cards": [
    {
      "id": "card-0", "node": "node-0", "slice_count": 4, "used_slices": 1,
      "memory_mib": 8192, "declared_free_mib": 7168, "measured_free_mib": 7168,
      "measured_used_mib": 1024, "sensitive_used_mib": 0,
      "measured_at_millis": 1000, "stale": false
    }
  ],
  "leases": [
    {
      "id": "lease-1", "pod_id": "pod-0", "card_id": "card-0", "node": "node-0",
      "state": "active", "start_millis": 1, "end_millis": 0,
      "last_active_millis": 1, "memory_mib": 1024, "slices": 1,
      "tenant": "a", "sensitive": false
    }
  ],
  "base_declared": {"card-0": 8192}
}`

func TestAuditCommandClean(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.json")
	if err := os.WriteFile(path, []byte(cleanAuditFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run([]string{"audit", "-input", path}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stdout = %s, stderr = %s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "audit: clean (1 cards, 1 leases)") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestAuditCommandReportsViolations(t *testing.T) {
	bad := strings.Replace(cleanAuditFixture, `"declared_free_mib": 7168`, `"declared_free_mib": 8000`, 1)
	path := filepath.Join(t.TempDir(), "audit.json")
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run([]string{"audit", "-input", path}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1; stdout = %s, stderr = %s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "declared free") {
		t.Fatalf("stdout = %q, want a declared-free violation", stdout.String())
	}
}

func TestAuditCommandRejectsInvalidInput(t *testing.T) {
	dir := t.TempDir()
	unknown := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknown, []byte(`{"cards":[],"leases":[],"typo":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"audit", "-input", unknown}, &stdout, &stderr); code != 1 {
		t.Fatalf("unknown field code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "unknown field") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if code := Run([]string{"audit"}, &stdout, &stderr); code != 2 {
		t.Fatalf("missing input code = %d, want 2", code)
	}
	if code := Run([]string{"audit", "-input", filepath.Join(dir, "missing.json")}, &stdout, &stderr); code != 1 {
		t.Fatalf("missing file code = %d, want 1", code)
	}
}
