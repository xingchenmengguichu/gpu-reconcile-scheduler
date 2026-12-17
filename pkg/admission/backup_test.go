package admission

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func makeBackupFixture(t *testing.T) (string, string) {
	t.Helper()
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
	if _, err := store.Complete("lease-1", 1100); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "events.jsonl")
	audit, err := OpenAuditLogWithOptions(auditPath, AuditLogOptions{MaxBytes: 200, Backups: 2})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := audit.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i), LeaseID: fmt.Sprintf("lease-%d", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	return journal, auditPath
}

func TestCreateVerifyRestoreBackupRoundTrip(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	manifest, err := CreateBackup(BackupOptions{
		JournalPath:  journal,
		AuditLogPath: auditPath,
		OutputDir:    outDir,
		NowMillis:    5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != backupVersion || manifest.CreatedAtMillis != 5000 || !manifest.AuditIncluded {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.JournalRevision != 2 || manifest.AuditBackups == 0 || manifest.AuditLastSequence != 4 {
		t.Fatalf("manifest metadata = %+v", manifest)
	}
	if _, err := VerifyBackup(outDir); err != nil {
		t.Fatalf("VerifyBackup: %v", err)
	}
	restoreDir := t.TempDir()
	restoredJournal := filepath.Join(restoreDir, "leases.json")
	restoredAudit := filepath.Join(restoreDir, "events.jsonl")
	if _, err := RestoreBackup(RestoreOptions{
		InputDir:     outDir,
		JournalPath:  restoredJournal,
		AuditLogPath: restoredAudit,
	}); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	store, err := lease.OpenStore(restoredJournal)
	if err != nil {
		t.Fatalf("open restored journal: %v", err)
	}
	if got, ok := store.Manager().Get("lease-1"); !ok || got.State != model.LeaseReleased {
		t.Fatalf("restored lease = %+v, ok=%v", got, ok)
	}
	if store.Revision() != manifest.JournalRevision || store.Epoch() != manifest.JournalEpoch {
		t.Fatalf("restored journal metadata mismatch: %d/%d", store.Epoch(), store.Revision())
	}
	events := readAuditSegments(t, restoredAudit, manifest.AuditBackups)
	if len(events) == 0 || events[len(events)-1].Sequence != 4 {
		t.Fatalf("restored audit events = %+v", events)
	}
}

func TestBackupRestorePreservesCompactedRequestTombstone(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	store, err := lease.OpenStore(journal)
	if err != nil {
		t.Fatal(err)
	}
	card := model.Card{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}
	placement := model.Placement{Node: "node-a", CardID: "card-a"}
	pod := model.Pod{ID: "pod-tombstone", Slices: 1, MemoryMiB: 1024}
	created, _, err := store.AdmitWithOptions(pod, placement, card, 1000, lease.CreateOptions{RequestID: "backup-req"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(created.ID, 1100); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.Compact(2000); err != nil || removed != 1 {
		t.Fatalf("compact removed=%d err=%v", removed, err)
	}
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, OutputDir: outDir}); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "leases.json")
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: restored}); err != nil {
		t.Fatal(err)
	}
	reopened, err := lease.OpenStore(restored)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.AdmitWithOptions(pod, placement, card, 2500, lease.CreateOptions{RequestID: "backup-req"}); !errors.Is(err, lease.ErrRequestCompacted) {
		t.Fatalf("restored tombstone replay err = %v, want ErrRequestCompacted", err)
	}
}

func TestCreateBackupRefusesBusyWriterAndNonEmptyOutput(t *testing.T) {
	journal, _ := makeBackupFixture(t)
	release, err := lease.TryLockWriter(journal)
	if err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, OutputDir: outDir}); !errors.Is(err, lease.ErrWriterBusy) {
		t.Fatalf("CreateBackup with held writer lock err = %v, want ErrWriterBusy", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, OutputDir: outDir, NowMillis: 5000}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, OutputDir: outDir, NowMillis: 5000}); err == nil {
		t.Fatal("CreateBackup overwrote a non-empty output directory without -force")
	}
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, OutputDir: outDir, Force: true, NowMillis: 5001}); err != nil {
		t.Fatalf("CreateBackup with force: %v", err)
	}
}

func TestVerifyBackupDetectsTampering(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000}); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(string){
		"journal byte": func(dir string) {
			path := filepath.Join(dir, backupJournalName)
			data, _ := os.ReadFile(path)
			data[len(data)-1] = ' '
			_ = os.WriteFile(path, data, 0o600)
		},
		"audit byte": func(dir string) {
			path := filepath.Join(dir, backupAuditName)
			data, _ := os.ReadFile(path)
			data[0] = '['
			_ = os.WriteFile(path, data, 0o600)
		},
		"missing file": func(dir string) {
			_ = os.Remove(filepath.Join(dir, backupAuditName+".1"))
		},
		"manifest hash": func(dir string) {
			path := filepath.Join(dir, BackupManifestName)
			data, _ := os.ReadFile(path)
			data[0] = ' '
			_ = os.WriteFile(path, data, 0o600)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "backup")
			if _, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: dir, NowMillis: 5000}); err != nil {
				t.Fatal(err)
			}
			mutate(dir)
			if _, err := VerifyBackup(dir); err == nil {
				t.Fatalf("VerifyBackup accepted %s tampering", name)
			}
		})
	}
}

func TestRestoreBackupRefusesExistingTargetsAndBusyWriter(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	targetJournal := filepath.Join(dir, "leases.json")
	targetAudit := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(targetJournal, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit}); err == nil {
		t.Fatal("RestoreBackup overwrote an existing target without -force")
	}
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit, Force: true}); err != nil {
		t.Fatalf("RestoreBackup with force: %v", err)
	}
	release, err := lease.TryLockWriter(targetJournal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit, Force: true}); !errors.Is(err, lease.ErrWriterBusy) {
		t.Fatalf("RestoreBackup with held writer lock err = %v, want ErrWriterBusy", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal}); err == nil {
		t.Fatal("RestoreBackup accepted a backup with audit log but no audit target")
	}
}

func TestCreateBackupRejectsCorruptJournalAndMissingAudit(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "leases.json")
	if err := os.WriteFile(journal, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, OutputDir: outDir}); err == nil {
		t.Fatal("CreateBackup accepted a corrupt journal")
	}
	validJournal, auditPath := makeBackupFixture(t)
	if _, err := CreateBackup(BackupOptions{JournalPath: validJournal, AuditLogPath: filepath.Join(dir, "missing.jsonl"), OutputDir: outDir}); err == nil {
		t.Fatal("CreateBackup accepted a missing audit log")
	}
	if _, err := CreateBackup(BackupOptions{JournalPath: validJournal, AuditLogPath: validJournal, OutputDir: outDir}); err == nil {
		t.Fatal("CreateBackup accepted identical journal and audit paths")
	}
	_ = auditPath
}
