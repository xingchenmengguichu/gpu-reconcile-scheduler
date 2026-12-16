package admission

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func readAuditSegments(t *testing.T, path string, backups int) []AuditEvent {
	t.Helper()
	var all []AuditEvent
	for index := backups; index >= 1; index-- {
		backupPath := auditBackupPath(path, index)
		if _, err := os.Stat(backupPath); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		events, err := ReadAuditLog(backupPath)
		if err != nil {
			t.Fatalf("read %s: %v", backupPath, err)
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

func TestAuditLogRotatesAndPreservesSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 150, Backups: 2}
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
	if _, err := os.Stat(auditBackupPath(path, 1)); err != nil {
		t.Fatalf("rotation did not create backup .1: %v", err)
	}
	if _, err := os.Stat(auditBackupPath(path, 2)); err != nil {
		t.Fatalf("rotation did not create backup .2: %v", err)
	}
	events := readAuditSegments(t, path, 2)
	if len(events) == 0 {
		t.Fatal("no audit events survived rotation")
	}
	for i := 1; i < len(events); i++ {
		if events[i].Sequence != events[i-1].Sequence+1 {
			t.Fatalf("segment sequences are not contiguous: %d then %d", events[i-1].Sequence, events[i].Sequence)
		}
	}
	if events[len(events)-1].Sequence != 6 {
		t.Fatalf("last surviving sequence = %d, want 6", events[len(events)-1].Sequence)
	}

	reopened, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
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
	events = readAuditSegments(t, path, 2)
	if events[len(events)-1].Sequence != 7 {
		t.Fatalf("last sequence after reopen append = %d, want 7", events[len(events)-1].Sequence)
	}
}

func TestAuditLogPrunesOldBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 150, Backups: 2}
	log, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(auditBackupPath(path, 3)); !os.IsNotExist(err) {
		t.Fatalf("backup .3 exists with Backups=2: err=%v", err)
	}
	events := readAuditSegments(t, path, 2)
	if len(events) == 0 || events[0].Sequence <= 1 {
		t.Fatalf("old backups were not pruned: first surviving=%+v", events)
	}
	if events[len(events)-1].Sequence != 10 {
		t.Fatalf("last sequence = %d, want 10", events[len(events)-1].Sequence)
	}
}

func TestAuditLogRotationRecoversSequenceFromBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 150, Backups: 2}
	log, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := log.Append(AuditEvent{AtMillis: int64(100 + i), Kind: "admit", PodID: fmt.Sprintf("pod-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	recovered, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.LastSequence() != 2 {
		t.Fatalf("recovered LastSequence = %d, want 2", recovered.LastSequence())
	}
	if err := recovered.Append(AuditEvent{AtMillis: 200, Kind: "complete"}); err != nil {
		t.Fatal(err)
	}
	if recovered.LastSequence() != 3 {
		t.Fatalf("sequence after recovery append = %d, want 3", recovered.LastSequence())
	}
	if err := recovered.Close(); err != nil {
		t.Fatal(err)
	}
	events := readAuditSegments(t, path, 2)
	if events[len(events)-1].Sequence != 3 {
		t.Fatalf("last sequence = %d, want 3", events[len(events)-1].Sequence)
	}
}

func TestAuditLogRotationRejectsCorruptBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 150, Backups: 2}
	cases := map[string]func(string){
		"corrupt backup": func(target string) {
			if err := os.WriteFile(target+".1", []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"truncated backup": func(target string) {
			if err := os.WriteFile(target+".1", []byte(`{"sequence":1,"at_millis":100,"kind":"admit"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"gap between backups": func(target string) {
			if err := os.WriteFile(target+".2", []byte(`{"sequence":1,"at_millis":100,"kind":"admit"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target+".1", []byte(`{"sequence":3,"at_millis":100,"kind":"admit"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"missing newest backup": func(target string) {
			if err := os.WriteFile(target+".2", []byte(`{"sequence":1,"at_millis":100,"kind":"admit"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"current gap after backup": func(target string) {
			if err := os.WriteFile(target+".1", []byte(`{"sequence":1,"at_millis":100,"kind":"admit"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(`{"sequence":3,"at_millis":100,"kind":"admit"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "events.jsonl")
			if err := os.WriteFile(target, []byte(`{"sequence":1,"at_millis":100,"kind":"admit"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			setup(target)
			if _, err := OpenAuditLogWithOptions(target, opts); err == nil {
				t.Fatalf("OpenAuditLogWithOptions accepted %s", name)
			}
		})
	}
	if _, err := OpenAuditLogWithOptions(path, AuditLogOptions{MaxBytes: 1, Backups: 0}); err == nil {
		t.Fatal("rotation with zero backups was accepted")
	}
	if _, err := OpenAuditLogWithOptions(path, AuditLogOptions{MaxBytes: -1, Backups: 1}); err == nil {
		t.Fatal("negative max bytes was accepted")
	}
}

func TestAuditLogConcurrentAppendDuringRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	opts := AuditLogOptions{MaxBytes: 300, Backups: 4}
	log, err := OpenAuditLogWithOptions(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				if err := log.Append(AuditEvent{AtMillis: 100, Kind: "admit", PodID: fmt.Sprintf("w%d-%d", worker, i)}); err != nil {
					t.Errorf("append: %v", err)
				}
			}
		}(worker)
	}
	wg.Wait()
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	events := readAuditSegments(t, path, 4)
	if len(events) == 0 {
		t.Fatal("no events survived concurrent rotation")
	}
	for i := 1; i < len(events); i++ {
		if events[i].Sequence != events[i-1].Sequence+1 {
			t.Fatalf("concurrent rotation produced non-contiguous sequences: %d then %d", events[i-1].Sequence, events[i].Sequence)
		}
	}
	if events[len(events)-1].Sequence != 40 {
		t.Fatalf("last sequence = %d, want 40", events[len(events)-1].Sequence)
	}
}
