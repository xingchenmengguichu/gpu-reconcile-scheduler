package admission

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func resolvedAuditEvents(t *testing.T, path string, backups int) []AuditEvent {
	t.Helper()
	var all []AuditEvent
	for index := backups; index >= 1; index-- {
		segmentPath, _, exists, err := auditBackupLocation(path, index)
		if err != nil {
			t.Fatalf("resolve backup %d: %v", index, err)
		}
		if !exists {
			continue
		}
		events, err := ReadAuditLog(segmentPath)
		if err != nil {
			t.Fatalf("read %s: %v", segmentPath, err)
		}
		all = append(all, events...)
	}
	if _, err := os.Stat(path); err == nil {
		events, err := ReadAuditLog(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		all = append(all, events...)
	}
	return all
}

func assertContiguousAudit(t *testing.T, events []AuditEvent, wantLast int) {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("no surviving audit events")
	}
	for i := 1; i < len(events); i++ {
		if events[i].Sequence != events[i-1].Sequence+1 {
			t.Fatalf("audit sequences are not contiguous: %d then %d", events[i-1].Sequence, events[i].Sequence)
		}
	}
	if last := events[len(events)-1].Sequence; last != uint64(wantLast) {
		t.Fatalf("last surviving sequence = %d, want %d", last, wantLast)
	}
}

func TestAuditLogCompressedRotationPreservesSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 150, Backups: 2, Compress: true}
	log, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i)}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	for _, index := range []int{1, 2} {
		gzPath := auditBackupPath(path, index) + ".gz"
		if _, err := os.Stat(gzPath); err != nil {
			t.Fatalf("compressed rotation did not create %s: %v", gzPath, err)
		}
		if _, err := os.Stat(auditBackupPath(path, index)); !os.IsNotExist(err) {
			t.Fatalf("plain backup .%d exists with compression enabled: %v", index, err)
		}
		if events, err := ReadAuditLog(gzPath); err != nil || len(events) == 0 {
			t.Fatalf("ReadAuditLog(%s) = %d events, err=%v", gzPath, len(events), err)
		}
	}
	events := resolvedAuditEvents(t, path, 2)
	assertContiguousAudit(t, events, 6)

	reopened, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatalf("reopen compressed log: %v", err)
	}
	if reopened.LastSequence() != 6 {
		t.Fatalf("reopened LastSequence = %d, want 6", reopened.LastSequence())
	}
	if err := reopened.Append(AuditEvent{AtMillis: 200, Kind: "reclaim"}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	assertContiguousAudit(t, resolvedAuditEvents(t, path, 2), 7)
}

func TestAuditLogCompressedRotationRejectsCorruptGzipAndDuplicateForms(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 150, Backups: 2, Compress: true}
	log, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	gzPath := auditBackupPath(path, 1) + ".gz"
	if _, err := os.Stat(gzPath); err != nil {
		t.Fatalf("expected %s: %v", gzPath, err)
	}
	if err := os.WriteFile(gzPath, []byte("not a gzip segment\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAuditLogWithOptions(path, opts); err == nil {
		t.Fatal("OpenAuditLogWithOptions accepted a corrupt gzip backup")
	}
	if _, err := ReadAuditLog(gzPath); err == nil {
		t.Fatal("ReadAuditLog accepted corrupt gzip")
	}

	both := filepath.Join(t.TempDir(), "events.jsonl")
	line := []byte(`{"sequence":1,"at_millis":100,"kind":"admit"}` + "\n")
	if err := os.WriteFile(both, line, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditBackupPath(both, 1), line, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditBackupPath(both, 1)+".gz", line, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAuditLogWithOptions(both, AuditLogOptions{MaxBytes: 150, Backups: 2}); err == nil || !strings.Contains(err.Error(), "both plain and gzip form") {
		t.Fatalf("OpenAuditLogWithOptions with both forms err = %v, want both-forms error", err)
	}
}

func TestAuditLogMixedPlainAndCompressedBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	plain := AuditLogOptions{MaxBytes: 150, Backups: 3}
	log, err := OpenAuditLogWithOptions(path, plain)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("plain-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	compressed := AuditLogOptions{MaxBytes: 150, Backups: 3, Compress: true}
	log, err = OpenAuditLogWithOptions(path, compressed)
	if err != nil {
		t.Fatalf("enable compression on existing plain backups: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(200 + i), Kind: "admit", PodID: fmt.Sprintf("compressed-%d", i)}); err != nil {
			t.Fatalf("append compressed %d: %v", i, err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(auditBackupPath(path, 1) + ".gz"); err != nil {
		t.Fatalf("newest rotated segment is not compressed: %v", err)
	}
	hasPlain := false
	for index := 2; index <= 3; index++ {
		if _, err := os.Stat(auditBackupPath(path, index)); err == nil {
			hasPlain = true
		}
	}
	if !hasPlain {
		t.Fatal("older plain backup segments were not shifted and preserved")
	}
	assertContiguousAudit(t, resolvedAuditEvents(t, path, 3), 7)
	reopened, err := OpenAuditLogWithOptions(path, compressed)
	if err != nil {
		t.Fatalf("reopen mixed backups: %v", err)
	}
	if reopened.LastSequence() != 7 {
		t.Fatalf("LastSequence = %d, want 7", reopened.LastSequence())
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRestorePreservesCompressedAuditSegments(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	if _, err := store.Admit(model.Pod{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
		model.Placement{Node: "node-a", CardID: "card-a"}, card, 1000); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 150, Backups: 2, Compress: true}
	audit, err := OpenAuditLogWithOptions(auditPath, opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if err := audit.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "backup")
	manifest, err := CreateBackup(BackupOptions{
		JournalPath:  journal,
		AuditLogPath: auditPath,
		OutputDir:    outDir,
		NowMillis:    5000,
	})
	if err != nil {
		t.Fatalf("CreateBackup with compressed audit: %v", err)
	}
	if _, err := VerifyBackup(outDir); err != nil {
		t.Fatalf("VerifyBackup with compressed audit: %v", err)
	}
	foundGzip := false
	for _, entry := range manifest.Files {
		if entry.Role == "audit_backup" && strings.HasSuffix(entry.Name, ".gz") {
			foundGzip = true
		}
	}
	if !foundGzip {
		t.Fatalf("backup manifest did not preserve compressed segment names: %+v", manifest.Files)
	}
	restoreDir := t.TempDir()
	restoredJournal := filepath.Join(restoreDir, "leases.json")
	restoredAudit := filepath.Join(restoreDir, "events.jsonl")
	if _, err := RestoreBackup(RestoreOptions{
		InputDir:     outDir,
		JournalPath:  restoredJournal,
		AuditLogPath: restoredAudit,
	}); err != nil {
		t.Fatalf("RestoreBackup with compressed audit: %v", err)
	}
	if _, err := os.Stat(restoredAudit + ".1.gz"); err != nil {
		t.Fatalf("restore did not write compressed segment: %v", err)
	}
	reopened, err := OpenAuditLogWithOptions(restoredAudit, opts)
	if err != nil {
		t.Fatalf("open restored compressed audit: %v", err)
	}
	if reopened.LastSequence() != 6 {
		t.Fatalf("restored LastSequence = %d, want 6", reopened.LastSequence())
	}
	if err := reopened.Append(AuditEvent{AtMillis: 300, Kind: "complete"}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	assertContiguousAudit(t, resolvedAuditEvents(t, restoredAudit, 2), 7)
	if err := os.WriteFile(filepath.Join(outDir, "audit.jsonl.1.gz"), []byte("tampered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBackup(outDir); err == nil {
		t.Fatal("VerifyBackup accepted a tampered compressed audit segment")
	}
}
