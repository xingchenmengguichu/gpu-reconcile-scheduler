package admission

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

type readinessCards struct {
	cards []model.Card
	err   error
	now   *int64
}

func (s readinessCards) Cards(nowMillis int64) ([]model.Card, error) {
	if s.now != nil {
		*s.now = nowMillis
	}
	return s.cards, s.err
}

func TestReadinessValidatesConfiguredCardSource(t *testing.T) {
	store, err := lease.OpenStore(filepath.Join(t.TempDir(), "leases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var now int64
	validCard := []model.Card{{ID: "card-a", Node: "node-a", SliceCount: 2, MemoryMiB: 2048}}
	opts := ServerOptions{
		Store:        store,
		Cards:        readinessCards{cards: validCard, now: &now},
		ReadyTimeout: time.Second,
		Now:          func() int64 { return 1234 },
	}
	if err := opts.readiness(true); err != nil {
		t.Fatalf("readiness with valid cards: %v", err)
	}
	if now != 1234 {
		t.Fatalf("card source clock = %d, want 1234", now)
	}
	opts.Cards = readinessCards{err: errors.New("telemetry unavailable")}
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "telemetry unavailable") {
		t.Fatalf("readiness with failing card source = %v", err)
	}
	opts.Cards = readinessCards{}
	if err := opts.readiness(true); err == nil || !strings.Contains(err.Error(), "no cards") {
		t.Fatalf("readiness with empty card source = %v", err)
	}
}

func TestVerifyBackupRejectsExtraEntries(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBackup(outDir); err != nil {
		t.Fatalf("clean backup rejected: %v", err)
	}
	extra := filepath.Join(outDir, "unexpected.txt")
	if err := os.WriteFile(extra, []byte("extra"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBackup(outDir); err == nil || !strings.Contains(err.Error(), "unexpected entry") {
		t.Fatalf("VerifyBackup with extra file = %v", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(outDir, "nested"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBackup(outDir); err == nil || !strings.Contains(err.Error(), "unexpected entry") {
		t.Fatalf("VerifyBackup with extra directory = %v", err)
	}
}

func TestCreateBackupForceCleansStaleArtifactsAndRefusesUnrelatedFiles(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000}); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(outDir, backupAuditName+".99")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, Force: true, NowMillis: 5001}); err != nil {
		t.Fatalf("CreateBackup force over stale artifact: %v", err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale backup artifact survived force backup: %v", err)
	}
	if _, err := VerifyBackup(outDir); err != nil {
		t.Fatalf("VerifyBackup after force backup: %v", err)
	}
	unrelated := filepath.Join(outDir, "notes.txt")
	if err := os.WriteFile(unrelated, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, Force: true, NowMillis: 5002}); err == nil || !strings.Contains(err.Error(), "unrelated entry") {
		t.Fatalf("CreateBackup force with unrelated file err = %v", err)
	}
	if data, err := os.ReadFile(unrelated); err != nil || string(data) != "keep me" {
		t.Fatalf("unrelated file changed or removed: %q, %v", data, err)
	}
}

func TestRestoreBackupRejectsCollidingTargets(t *testing.T) {
	journal, auditPath := makeBackupFixture(t)
	outDir := filepath.Join(t.TempDir(), "backup")
	manifest, err := CreateBackup(BackupOptions{JournalPath: journal, AuditLogPath: auditPath, OutputDir: outDir, NowMillis: 5000})
	if err != nil {
		t.Fatal(err)
	}
	var segmentSuffix string
	for _, entry := range manifest.Files {
		if entry.Role == "audit_backup" {
			segmentSuffix = strings.TrimPrefix(entry.Name, backupAuditName+".")
			break
		}
	}
	if segmentSuffix == "" {
		t.Fatal("fixture backup has no audit segment")
	}
	t.Run("journal equals audit segment target", func(t *testing.T) {
		dir := t.TempDir()
		targetAudit := filepath.Join(dir, "events.jsonl")
		targetJournal := targetAudit + "." + segmentSuffix
		_, err := RestoreBackup(RestoreOptions{InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit})
		if err == nil || !strings.Contains(err.Error(), "collides") {
			t.Fatalf("colliding restore err = %v, want collision", err)
		}
	})
	t.Run("audit target equals marker", func(t *testing.T) {
		dir := t.TempDir()
		targetJournal := filepath.Join(dir, "leases.json")
		_, err := RestoreBackup(RestoreOptions{
			InputDir: outDir, JournalPath: targetJournal, AuditLogPath: lease.RestoreMarkerPath(targetJournal),
		})
		if err == nil || !strings.Contains(err.Error(), "restore marker") {
			t.Fatalf("marker collision err = %v, want restore marker", err)
		}
	})
	t.Run("audit target equals writer lock", func(t *testing.T) {
		dir := t.TempDir()
		targetJournal := filepath.Join(dir, "leases.json")
		_, err := RestoreBackup(RestoreOptions{
			InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetJournal + ".lock",
		})
		if err == nil || !strings.Contains(err.Error(), "writer lock") {
			t.Fatalf("lock collision err = %v, want writer lock", err)
		}
	})
	t.Run("journal equals stale audit segment", func(t *testing.T) {
		dir := t.TempDir()
		targetAudit := filepath.Join(dir, "events.jsonl")
		targetJournal := targetAudit + "." + strconv.Itoa(manifest.AuditBackups+99)
		if err := os.WriteFile(targetJournal, []byte("existing stale segment"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := RestoreBackup(RestoreOptions{
			InputDir: outDir, JournalPath: targetJournal, AuditLogPath: targetAudit, Force: true,
		})
		if err == nil || !strings.Contains(err.Error(), "collides") {
			t.Fatalf("stale segment collision err = %v, want collision", err)
		}
		if _, err := os.Stat(lease.RestoreMarkerPath(targetJournal)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restore marker created after collision: %v", err)
		}
	})
}
