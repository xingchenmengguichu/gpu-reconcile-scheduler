package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/admission"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func makeCLIBackupFixture(t *testing.T) (string, string) {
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
	auditPath := filepath.Join(dir, "events.jsonl")
	audit, err := admission.OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Append(admission.AuditEvent{AtMillis: 1000, Kind: "admit", PodID: "pod-1", LeaseID: "lease-1"}); err != nil {
		t.Fatal(err)
	}
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}
	return journal, auditPath
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestBackupCLIEndToEnd(t *testing.T) {
	journal, auditPath := makeCLIBackupFixture(t)
	backupDir := filepath.Join(t.TempDir(), "backup")

	code, stdout, stderr := runCLI(t, "backup", "create", "-journal", journal, "-audit-log", auditPath, "-output", backupDir, "-json")
	if code != 0 {
		t.Fatalf("backup create code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, `"version": 1`) || !strings.Contains(stdout, `"audit_included": true`) {
		t.Fatalf("backup create json = %s", stdout)
	}
	if _, err := os.Stat(filepath.Join(backupDir, admission.BackupManifestName)); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}

	code, stdout, stderr = runCLI(t, "backup", "verify", "-input", backupDir)
	if code != 0 || !strings.Contains(stdout, "backup verify: version=1") {
		t.Fatalf("backup verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}

	restoreDir := t.TempDir()
	restoredJournal := filepath.Join(restoreDir, "leases.json")
	restoredAudit := filepath.Join(restoreDir, "events.jsonl")
	code, _, stderr = runCLI(t, "backup", "restore", "-input", backupDir, "-journal", restoredJournal, "-audit-log", restoredAudit)
	if code != 0 {
		t.Fatalf("backup restore code=%d stderr=%s", code, stderr)
	}
	store, err := lease.OpenStore(restoredJournal)
	if err != nil {
		t.Fatalf("restored journal: %v", err)
	}
	if _, ok := store.Manager().Get("lease-1"); !ok {
		t.Fatal("restored journal is missing lease-1")
	}
	events, err := admission.ReadAuditLog(restoredAudit)
	if err != nil || len(events) != 1 || events[0].Sequence != 1 {
		t.Fatalf("restored audit = %+v, err=%v", events, err)
	}

	if code, _, stderr := runCLI(t, "backup", "restore", "-input", backupDir, "-journal", restoredJournal, "-audit-log", restoredAudit); code != 1 {
		t.Fatalf("restore over existing target code=%d stderr=%s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "backup", "restore", "-input", backupDir, "-journal", restoredJournal, "-audit-log", restoredAudit, "-force"); code != 0 {
		t.Fatalf("forced restore code=%d stderr=%s", code, stderr)
	}

	if err := os.WriteFile(filepath.Join(backupDir, admission.BackupManifestName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLI(t, "backup", "verify", "-input", backupDir); code != 1 {
		t.Fatalf("verify tampered manifest code=%d, want 1", code)
	}
}

func TestBackupCLIUsageErrors(t *testing.T) {
	code, _, _ := runCLI(t, "backup")
	if code != 2 {
		t.Fatalf("missing subcommand code=%d, want 2", code)
	}
	code, _, _ = runCLI(t, "backup", "unknown")
	if code != 2 {
		t.Fatalf("unknown subcommand code=%d, want 2", code)
	}
	code, _, _ = runCLI(t, "backup", "create")
	if code != 2 {
		t.Fatalf("missing create flags code=%d, want 2", code)
	}
	code, _, _ = runCLI(t, "backup", "verify")
	if code != 2 {
		t.Fatalf("missing verify input code=%d, want 2", code)
	}
	code, _, _ = runCLI(t, "backup", "restore", "-input", "x")
	if code != 2 {
		t.Fatalf("missing restore journal code=%d, want 2", code)
	}
	code, _, _ = runCLI(t, "backup", "verify", "-input", filepath.Join(t.TempDir(), "missing"))
	if code != 1 {
		t.Fatalf("missing backup dir code=%d, want 1", code)
	}
}
