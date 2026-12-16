package admission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAuditLogForCrashTest(t *testing.T, path string, count int) {
	t.Helper()
	log, err := OpenAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAuditLogRecoversCrashDuplicatePlainAndGzip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	writeAuditLogForCrashTest(t, path, 2)
	plain := auditBackupPath(path, 1)
	if err := os.Rename(path, plain); err != nil {
		t.Fatal(err)
	}
	if err := compressAuditSegment(plain, plain+".gz"); err != nil {
		t.Fatal(err)
	}
	// Crash state: both plain and gzip .1 exist, with no current file.
	log, err := OpenAuditLogWithOptions(path, AuditLogOptions{MaxBytes: 200, Backups: 2, Compress: true})
	if err != nil {
		t.Fatalf("OpenAuditLogWithOptions after install-before-remove crash: %v", err)
	}
	if log.LastSequence() != 2 {
		t.Fatalf("recovered sequence = %d, want 2", log.LastSequence())
	}
	if _, err := os.Stat(plain); !os.IsNotExist(err) {
		t.Fatalf("healed plain duplicate still exists: %v", err)
	}
	if _, err := os.Stat(plain + ".gz"); err != nil {
		t.Fatalf("compressed segment missing after heal: %v", err)
	}
	if err := log.Append(AuditEvent{AtMillis: 200, Kind: "complete"}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	assertContiguousAudit(t, resolvedAuditEvents(t, path, 2), 3)
}

func TestAuditLogRecoversCrashPlainBackupWithoutCompression(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	writeAuditLogForCrashTest(t, path, 2)
	plain := auditBackupPath(path, 1)
	if err := os.Rename(path, plain); err != nil {
		t.Fatal(err)
	}
	// Crash state after renaming current to .1 but before compressing it.
	log, err := OpenAuditLogWithOptions(path, AuditLogOptions{MaxBytes: 200, Backups: 2, Compress: true})
	if err != nil {
		t.Fatalf("OpenAuditLogWithOptions after plain-backup crash: %v", err)
	}
	if log.LastSequence() != 2 {
		t.Fatalf("recovered sequence = %d, want 2", log.LastSequence())
	}
	if err := log.Append(AuditEvent{AtMillis: 200, Kind: "complete"}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	assertContiguousAudit(t, resolvedAuditEvents(t, path, 2), 3)
}

func TestAuditLogRejectsDifferingDuplicateAuditForms(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	plain := auditBackupPath(path, 1)
	writeAuditLogForCrashTest(t, plain, 2)
	other := filepath.Join(dir, "other.jsonl")
	writeAuditLogForCrashTest(t, other, 3)
	if err := compressAuditSegment(other, plain+".gz"); err != nil {
		t.Fatal(err)
	}
	_, err := OpenAuditLogWithOptions(path, AuditLogOptions{MaxBytes: 200, Backups: 2, Compress: true})
	if err == nil || !strings.Contains(err.Error(), "both plain and gzip form") {
		t.Fatalf("OpenAuditLogWithOptions differing duplicate err = %v, want both-forms error", err)
	}
	if _, statErr := os.Stat(plain); statErr != nil {
		t.Fatalf("differing plain segment was removed: %v", statErr)
	}
	if _, statErr := os.Stat(plain + ".gz"); statErr != nil {
		t.Fatalf("differing gzip segment was removed: %v", statErr)
	}
}
