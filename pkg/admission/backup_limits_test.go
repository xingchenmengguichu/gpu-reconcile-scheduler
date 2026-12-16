package admission

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVerifyBackupRejectsOversizedAuditCountBeforeAllocation(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"version":1,"created_at_millis":1,"journal_epoch":0,"journal_revision":0,"audit_included":true,"audit_backups":999999999,"files":[{"name":"journal.json","role":"journal","bytes":0,"sha256":""}]}`
	if err := os.WriteFile(filepath.Join(dir, BackupManifestName), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := VerifyBackup(dir)
	if err == nil || !strings.Contains(err.Error(), "exceeds listed files") {
		t.Fatalf("VerifyBackup err = %v, want audit count bound error", err)
	}
}

func TestCanonicalRestorePathCaseFoldsOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("case-insensitive filesystem check is Windows-specific")
	}
	dir := t.TempDir()
	upper := strings.ToUpper(filepath.Join(dir, "Leases.json"))
	lower := strings.ToLower(filepath.Join(dir, "leases.json"))
	if canonicalRestorePath(upper) != canonicalRestorePath(lower) {
		t.Fatalf("Windows paths with different case did not canonicalize equally: %q vs %q", canonicalRestorePath(upper), canonicalRestorePath(lower))
	}
	if !samePath(upper, lower) {
		t.Fatal("samePath missed a Windows case-only collision")
	}
}
