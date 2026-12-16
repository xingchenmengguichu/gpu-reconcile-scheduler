package admission

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
)

func TestRestoreBackupRejectsStaleAuditSegmentsUnlessForced(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{
		JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000,
	}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	targetJournal := filepath.Join(dir, "leases.json")
	targetAudit := filepath.Join(dir, "events.jsonl")
	stale := targetAudit + ".7"
	if err := os.WriteFile(stale, []byte(`{"sequence":1,"at_millis":1,"kind":"admit"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit}); err == nil || !strings.Contains(err.Error(), "stale audit segment") {
		t.Fatalf("RestoreBackup without force err = %v, want stale segment refusal", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("stale segment removed before force restore: %v", err)
	}
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit, Force: true}); err != nil {
		t.Fatalf("RestoreBackup with force: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale audit segment survived restore: %v", err)
	}
	if _, err := os.Stat(lease.RestoreMarkerPath(targetJournal)); !os.IsNotExist(err) {
		t.Fatalf("restore marker exists after success: %v", err)
	}
	restoredAudit, err := OpenAuditLogWithOptions(targetAudit, AuditLogOptions{MaxBytes: 200, Backups: 2})
	if err != nil {
		t.Fatalf("open restored audit: %v", err)
	}
	if restoredAudit.LastSequence() != 4 {
		t.Fatalf("restored audit last sequence = %d, want 4", restoredAudit.LastSequence())
	}
	if err := restoredAudit.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreBackupRejectsExistingMarker(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{
		JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000,
	}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	targetJournal := filepath.Join(dir, "leases.json")
	targetAudit := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(lease.RestoreMarkerPath(targetJournal), []byte("pending\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit}); err == nil || !strings.Contains(err.Error(), "restore marker") {
		t.Fatalf("RestoreBackup with existing marker err = %v, want marker refusal", err)
	}
}

func TestRestoreBackupRollsBackOnInstallFailure(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{
		JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000,
	}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	targetJournal := filepath.Join(dir, "leases.json")
	targetAudit := filepath.Join(dir, "events.jsonl")
	oldJournal := []byte(`{"version":1,"leases":[],"revision":7}`)
	oldAudit := []byte(`{"sequence":1,"at_millis":1,"kind":"admit"}` + "\n")
	if err := os.WriteFile(targetJournal, oldJournal, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetAudit, oldAudit, 0o600); err != nil {
		t.Fatal(err)
	}
	previousRename := restoreRename
	restoreRename = func(src, dst string) error {
		if dst == targetJournal {
			return errors.New("injected journal install failure")
		}
		return os.Rename(src, dst)
	}
	defer func() { restoreRename = previousRename }()
	if _, err := RestoreBackup(RestoreOptions{
		InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit, Force: true,
	}); err == nil || !strings.Contains(err.Error(), "injected journal install failure") {
		t.Fatalf("RestoreBackup failure err = %v, want injected failure", err)
	}
	gotJournal, err := os.ReadFile(targetJournal)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJournal) != string(oldJournal) {
		t.Fatalf("journal was not rolled back: %q", gotJournal)
	}
	gotAudit, err := os.ReadFile(targetAudit)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotAudit) != string(oldAudit) {
		t.Fatalf("audit was not rolled back: %q", gotAudit)
	}
	if _, err := os.Stat(lease.RestoreMarkerPath(targetJournal)); !os.IsNotExist(err) {
		t.Fatalf("marker survived successful rollback: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".restore-") {
			t.Fatalf("restore temp file survived rollback: %s", entry.Name())
		}
	}
}
