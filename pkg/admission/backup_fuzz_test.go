package admission

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gzipAuditFixture(t testing.TB, plain []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(plain); err != nil {
		t.Fatalf("write gzip fixture: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close gzip fixture: %v", err)
	}
	return buffer.Bytes()
}

const fuzzAuditLine = "{\"sequence\":1,\"at_millis\":1000,\"kind\":\"admit\",\"pod_id\":\"pod-1\"}\n"

func FuzzAuditSegmentParsing(f *testing.F) {
	directory, err := os.MkdirTemp("", "admission-audit-fuzz-")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = os.RemoveAll(directory) })
	currentPath := filepath.Join(directory, "events.jsonl")
	plainBackup := currentPath + ".1"
	gzipBackup := currentPath + ".1.gz"
	validPlain := []byte(fuzzAuditLine)
	validGzip := gzipAuditFixture(f, validPlain)
	f.Add(validPlain, []byte(nil), uint8(0))
	f.Add([]byte(nil), validGzip, uint8(1))
	f.Add(validPlain, validGzip, uint8(2))
	f.Add([]byte(`{"sequence":1,"at_millis":1000,"kind":"admit"}`), []byte(nil), uint8(0))
	f.Add([]byte("not-json\n"), []byte(nil), uint8(0))
	f.Add([]byte(""), []byte(nil), uint8(0))
	f.Add([]byte(nil), []byte("not-gzip"), uint8(1))
	f.Add([]byte(nil), []byte(""), uint8(1))
	f.Add(validPlain, []byte("not-gzip"), uint8(2))
	f.Add([]byte("different\n"), validGzip, uint8(2))
	f.Add([]byte(""), validGzip, uint8(2))
	f.Add([]byte("[]\n"), []byte(nil), uint8(0))

	f.Fuzz(func(t *testing.T, plain, compressed []byte, mode uint8) {
		if len(plain) > 1<<20 || len(compressed) > 1<<20 {
			return
		}
		for _, path := range []string{currentPath, plainBackup, gzipBackup} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Fatalf("remove audit fixture %s: %v", path, err)
			}
		}
		switch mode % 3 {
		case 0:
			if err := os.WriteFile(currentPath, plain, 0o600); err != nil {
				t.Fatalf("write current audit segment: %v", err)
			}
			if _, err := ReadAuditLog(currentPath); err != nil {
				return
			}
			log, err := OpenAuditLogWithOptions(currentPath, AuditLogOptions{MaxBytes: 200, Backups: 2, Compress: true})
			if err != nil {
				t.Fatalf("OpenAuditLogWithOptions after valid ReadAuditLog: %v", err)
			}
			if err := log.Close(); err != nil {
				t.Fatalf("close audit log: %v", err)
			}
		case 1:
			if err := os.WriteFile(gzipBackup, compressed, 0o600); err != nil {
				t.Fatalf("write gzip audit segment: %v", err)
			}
			if _, err := ReadAuditLog(gzipBackup); err != nil {
				return
			}
			log, err := OpenAuditLogWithOptions(currentPath, AuditLogOptions{MaxBytes: 200, Backups: 1, Compress: true})
			if err != nil {
				t.Fatalf("OpenAuditLogWithOptions after valid ReadAuditLog(gzip): %v", err)
			}
			if err := log.Close(); err != nil {
				t.Fatalf("close audit log: %v", err)
			}
		case 2:
			if err := os.WriteFile(plainBackup, plain, 0o600); err != nil {
				t.Fatalf("write plain audit backup: %v", err)
			}
			if err := os.WriteFile(gzipBackup, compressed, 0o600); err != nil {
				t.Fatalf("write gzip audit backup: %v", err)
			}
			log, err := OpenAuditLogWithOptions(currentPath, AuditLogOptions{MaxBytes: 200, Backups: 1, Compress: true})
			if err != nil {
				return
			}
			if _, statErr := os.Stat(plainBackup); !os.IsNotExist(statErr) {
				t.Fatalf("successful mixed plain/gzip open did not heal plain duplicate: %v", statErr)
			}
			if err := log.Close(); err != nil {
				t.Fatalf("close healed audit log: %v", err)
			}
		}
	})
}

func TestAuditSegmentParsingFailClosed(t *testing.T) {
	validPlain := []byte(fuzzAuditLine)
	validGzip := gzipAuditFixture(t, validPlain)
	cases := []struct {
		name     string
		plain    []byte
		gzip     []byte
		current  []byte
		mode     uint8
		wantText string
	}{
		{name: "corrupt gzip backup", gzip: []byte("not-gzip"), mode: 1, wantText: "gzip"},
		{name: "mixed forms differ", plain: validPlain, gzip: gzipAuditFixture(t, []byte("{\"sequence\":2,\"at_millis\":1001,\"kind\":\"admit\"}\n")), mode: 2, wantText: "both plain and gzip form"},
		{name: "truncated trailing line", current: []byte(`{"sequence":1,"at_millis":1000,"kind":"admit"}`), mode: 0, wantText: "truncated"},
		{name: "empty line", current: []byte(fuzzAuditLine + "\n"), mode: 0, wantText: "empty line"},
		{name: "invalid json line", current: []byte("{}\n"), mode: 0, wantText: "no kind"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			directory := t.TempDir()
			currentPath := filepath.Join(directory, "events.jsonl")
			plainBackup := currentPath + ".1"
			gzipBackup := currentPath + ".1.gz"
			if len(testCase.current) > 0 {
				if err := os.WriteFile(currentPath, testCase.current, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if len(testCase.plain) > 0 {
				if err := os.WriteFile(plainBackup, testCase.plain, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if len(testCase.gzip) > 0 {
				if err := os.WriteFile(gzipBackup, testCase.gzip, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if testCase.mode == 0 {
				_, err := ReadAuditLog(currentPath)
				if err == nil || !strings.Contains(err.Error(), testCase.wantText) {
					t.Fatalf("ReadAuditLog error = %v, want substring %q", err, testCase.wantText)
				}
				return
			}
			_, err := OpenAuditLogWithOptions(currentPath, AuditLogOptions{MaxBytes: 200, Backups: 1, Compress: true})
			if err == nil || !strings.Contains(err.Error(), testCase.wantText) {
				t.Fatalf("OpenAuditLogWithOptions error = %v, want substring %q", err, testCase.wantText)
			}
		})
	}
	if len(validGzip) == 0 {
		t.Fatal("empty gzip fixture")
	}
}

func FuzzBackupManifestParsing(f *testing.F) {
	directory, err := os.MkdirTemp("", "admission-backup-manifest-fuzz-")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = os.RemoveAll(directory) })
	backupDirectory := filepath.Join(directory, "backup")
	if err := os.MkdirAll(backupDirectory, 0o750); err != nil {
		f.Fatal(err)
	}
	journalData := []byte(`{"version":1,"leases":[]}`)
	if err := os.WriteFile(filepath.Join(backupDirectory, backupJournalName), journalData, 0o600); err != nil {
		f.Fatal(err)
	}
	validManifest, err := json.Marshal(BackupManifest{
		Version:         1,
		CreatedAtMillis: 1000,
		Files: []BackupFile{{
			Name: backupJournalName, Role: "journal", Bytes: int64(len(journalData)), SHA256: sha256Hex(journalData),
		}},
	})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(validManifest)
	f.Add([]byte(`{"version":1,"version":1,"files":[]}`))
	f.Add([]byte(`{"version":2,"files":[]}`))
	f.Add([]byte(`{"version":1,"files":[],"unknown":true}`))
	f.Add([]byte(`{"version":1,"files":[]}{"version":1,"files":[]}`))
	f.Add([]byte(`{"version":1,"files":[{"name":"../journal.json","role":"journal","bytes":0,"sha256":""}]}`))
	f.Add([]byte(`{"version":1,"files":`))
	f.Add([]byte(`{`))
	f.Add([]byte(``))

	targetDirectory := filepath.Join(directory, "restored")
	if err := os.MkdirAll(targetDirectory, 0o750); err != nil {
		f.Fatal(err)
	}
	targetJournal := filepath.Join(targetDirectory, "leases.json")
	f.Fuzz(func(t *testing.T, manifestData []byte) {
		if len(manifestData) > 1<<20 {
			return
		}
		if err := os.WriteFile(filepath.Join(backupDirectory, BackupManifestName), manifestData, 0o600); err != nil {
			t.Fatalf("write manifest fixture: %v", err)
		}
		manifest, err := VerifyBackup(backupDirectory)
		if err != nil {
			return
		}
		if manifest.Version != 1 || manifest.CreatedAtMillis < 0 || len(manifest.Files) == 0 {
			t.Fatalf("VerifyBackup returned invalid manifest: %+v", manifest)
		}
		if _, err := RestoreBackup(RestoreOptions{
			InputDir: backupDirectory, JournalPath: targetJournal, Force: true,
		}); err != nil {
			t.Fatalf("RestoreBackup after successful VerifyBackup: %v", err)
		}
		restored, err := os.ReadFile(targetJournal)
		if err != nil {
			t.Fatalf("read restored journal: %v", err)
		}
		if !bytes.Equal(restored, journalData) {
			t.Fatalf("restored journal = %q, want %q", restored, journalData)
		}
	})
}

func FuzzBackupJournalRestore(f *testing.F) {
	directory, err := os.MkdirTemp("", "admission-backup-journal-fuzz-")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = os.RemoveAll(directory) })
	backupDirectory := filepath.Join(directory, "backup")
	if err := os.MkdirAll(backupDirectory, 0o750); err != nil {
		f.Fatal(err)
	}
	targetDirectory := filepath.Join(directory, "restored")
	if err := os.MkdirAll(targetDirectory, 0o750); err != nil {
		f.Fatal(err)
	}
	targetJournal := filepath.Join(targetDirectory, "leases.json")
	validJournal := []byte(`{"version":1,"revision":0,"next_seq":1,"leases":[{"ID":"lease-1","PodID":"pod-1","Placement":{"Node":"node-a","CardID":"card-a"},"State":"active","StartMillis":1000,"LastActiveMillis":1000,"MemoryMiB":1024,"Slices":1}]}`)
	validGzip := gzipAuditFixture(f, validJournal)
	f.Add(validJournal)
	f.Add([]byte(`{"version":1,"leases":[]}`))
	f.Add([]byte(`{"version":99,"leases":[]}`))
	f.Add(validJournal[:len(validJournal)/2])
	f.Add([]byte(`{"version":1,"leases":[{"ID":""}]}`))
	f.Add([]byte("{"))
	f.Add([]byte(""))
	f.Add(validGzip)
	f.Add([]byte(`{"version":1,"leases":[{"ID":"lease-1","PodID":"pod-1","Placement":{"CardID":"card-a"},"State":"active","StartMillis":1000,"LastActiveMillis":1000,"MemoryMiB":1024,"Slices":1,"terminal_evidence":{}}]}`))

	f.Fuzz(func(t *testing.T, journalData []byte) {
		if len(journalData) > 1<<20 {
			return
		}
		if err := os.WriteFile(filepath.Join(backupDirectory, backupJournalName), journalData, 0o600); err != nil {
			t.Fatalf("write backup journal: %v", err)
		}
		manifestData, err := json.Marshal(BackupManifest{
			Version:         1,
			CreatedAtMillis: 1000,
			Files: []BackupFile{{
				Name: backupJournalName, Role: "journal", Bytes: int64(len(journalData)), SHA256: sha256Hex(journalData),
			}},
		})
		if err != nil {
			t.Fatalf("marshal backup manifest: %v", err)
		}
		if err := os.WriteFile(filepath.Join(backupDirectory, BackupManifestName), manifestData, 0o600); err != nil {
			t.Fatalf("write backup manifest: %v", err)
		}
		if _, err := VerifyBackup(backupDirectory); err != nil {
			return
		}
		if _, err := RestoreBackup(RestoreOptions{
			InputDir: backupDirectory, JournalPath: targetJournal, Force: true,
		}); err != nil {
			t.Fatalf("RestoreBackup after successful VerifyBackup: %v", err)
		}
		restored, err := os.ReadFile(targetJournal)
		if err != nil {
			t.Fatalf("read restored journal: %v", err)
		}
		if !bytes.Equal(restored, journalData) {
			t.Fatalf("restored journal bytes differ from backup input")
		}
	})
}
