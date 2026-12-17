package admission

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditCompressedRotationSyncsInstalledSegmentBeforeRemovingPlain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 100, Backups: 2, Compress: true}
	log, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	type snapshot struct {
		plain bool
		gz    bool
	}
	var seen []snapshot
	previous := auditSyncDir
	auditSyncDir = func(dir string) error {
		_, plainErr := os.Stat(auditBackupPath(path, 1))
		_, gzErr := os.Stat(auditBackupPath(path, 1) + ".gz")
		seen = append(seen, snapshot{plain: plainErr == nil, gz: gzErr == nil})
		return previous(dir)
	}
	defer func() { auditSyncDir = previous }()
	for i := 0; i < 3; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i)}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	sawBoth := false
	for _, entry := range seen {
		if entry.plain && entry.gz {
			sawBoth = true
			break
		}
	}
	if !sawBoth {
		t.Fatalf("compressed rotation never fsynced the directory while both plain and gzip segments existed: %+v", seen)
	}
	for _, index := range []int{1, 2} {
		if _, err := os.Stat(auditBackupPath(path, index)); !os.IsNotExist(err) {
			t.Fatalf("plain backup .%d survives successful compression: %v", index, err)
		}
	}
	reopened, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatalf("reopen after compressed rotation: %v", err)
	}
	if reopened.LastSequence() != 3 {
		t.Fatalf("reopened last sequence = %d, want 3", reopened.LastSequence())
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAuditCompressedRotationSyncFailureLeavesRecoverableDuplicate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 100, Backups: 2, Compress: true}
	log, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	previous := auditSyncDir
	auditSyncDir = func(dir string) error {
		_, plainErr := os.Stat(auditBackupPath(path, 1))
		_, gzErr := os.Stat(auditBackupPath(path, 1) + ".gz")
		if plainErr == nil && gzErr == nil {
			return errors.New("injected sync failure after compressed install")
		}
		return previous(dir)
	}
	defer func() { auditSyncDir = previous }()
	if err := log.Append(AuditEvent{AtMillis: 100, Kind: "admit", PodID: "pod-0"}); err != nil {
		t.Fatalf("first append: %v", err)
	}
	if err := log.Append(AuditEvent{AtMillis: 101, Kind: "admit", PodID: "pod-1"}); err == nil || !strings.Contains(err.Error(), "injected sync failure") {
		t.Fatalf("second append error = %v, want injected sync failure", err)
	}
	// Both forms remain on disk and the duplicate is healed on reopen without
	// losing the first event.
	if _, err := os.Stat(auditBackupPath(path, 1)); err != nil {
		t.Fatalf("plain backup missing after sync failure: %v", err)
	}
	if _, err := os.Stat(auditBackupPath(path, 1) + ".gz"); err != nil {
		t.Fatalf("gzip backup missing after sync failure: %v", err)
	}
	auditSyncDir = previous
	reopened, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatalf("reopen after sync-failed rotation: %v", err)
	}
	if reopened.LastSequence() != 1 {
		t.Fatalf("reopened sequence = %d, want 1", reopened.LastSequence())
	}
	if err := reopened.Append(AuditEvent{AtMillis: 102, Kind: "admit", PodID: "pod-2"}); err != nil {
		t.Fatalf("append after reopen: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAuditRotationPrunesSegmentsBeyondConfiguredBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	wide := AuditLogOptions{MaxBytes: 100, Backups: 5, Compress: true}
	log, err := OpenAuditLogWithOptions(path, wide)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i)}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	indices, err := discoverAuditBackups(path)
	if err != nil || len(indices) < 3 {
		t.Fatalf("backups before narrowing = %v, err=%v; want at least 3", indices, err)
	}
	narrow := AuditLogOptions{MaxBytes: 100, Backups: 2, Compress: true}
	reopened, err := OpenAuditLogWithOptions(path, narrow)
	if err != nil {
		t.Fatalf("open with fewer backups: %v", err)
	}
	if err := reopened.Append(AuditEvent{AtMillis: 200, Kind: "admit", PodID: "pod-narrow"}); err != nil {
		t.Fatalf("append after narrowing: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	indices, err = discoverAuditBackups(path)
	if err != nil {
		t.Fatalf("discover after narrowing: %v", err)
	}
	if len(indices) != 2 || indices[0] != 2 || indices[1] != 1 {
		t.Fatalf("backups after narrowing = %v, want [2 1]", indices)
	}
	events := resolvedAuditEvents(t, path, 2)
	assertContiguousAudit(t, events, 6)
}

func TestAuditOpenRejectsSparseBackupSegmentsAndGzipCurrentPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	writeEvent := func(name string, sequence int) {
		body := fmt.Sprintf("{\"sequence\":%d,\"at_millis\":100,\"kind\":\"admit\"}\n", sequence)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeEvent("events.jsonl.1", 2)
	writeEvent("events.jsonl.3", 1)
	if _, err := OpenAuditLogWithOptions(path, AuditLogOptions{MaxBytes: 100, Backups: 5}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("Open accepted sparse backup segments: %v", err)
	}
	for _, name := range []string{"events.gz", "events.GZ"} {
		if _, err := OpenAuditLogWithOptions(filepath.Join(dir, name), AuditLogOptions{}); err == nil || !strings.Contains(err.Error(), ".gz") {
			t.Fatalf("Open(%s) error = %v, want .gz rejection", name, err)
		}
	}
}
