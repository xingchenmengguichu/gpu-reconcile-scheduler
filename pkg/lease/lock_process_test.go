package lease

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriterLockHelper(t *testing.T) {
	if os.Getenv("LEASE_LOCK_HELPER") != "1" {
		t.Skip("helper process only")
	}
	lock, err := acquireWriterLock("leases.json")
	if err != nil {
		t.Fatalf("helper acquire: %v", err)
	}
	if err := os.WriteFile("ready", []byte("ready"), 0o600); err != nil {
		_ = lock.release()
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat("release"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = lock.release()
			t.Fatal("timed out waiting for release marker")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := lock.release(); err != nil {
		t.Fatal(err)
	}
}

func TestWriterLockBlocksAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	proc, err := os.StartProcess(executable,
		[]string{executable, "-test.run=^TestWriterLockHelper$"},
		&os.ProcAttr{
			Dir:   dir,
			Env:   append(os.Environ(), "LEASE_LOCK_HELPER=1"),
			Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if proc.Pid != 0 {
			_ = proc.Kill()
			_, _ = proc.Wait()
		}
	}()
	waitForFile(t, filepath.Join(dir, "ready"), 10*time.Second)

	acquired := make(chan error, 1)
	go func() {
		lock, err := acquireWriterLock(filepath.Join(dir, "leases.json"))
		if err != nil {
			acquired <- err
			return
		}
		acquired <- lock.release()
	}()
	select {
	case err := <-acquired:
		t.Fatalf("acquired lock while helper held it: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(filepath.Join(dir, "release"), []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("parent acquire: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("parent did not acquire lock after release")
	}
	state, err := proc.Wait()
	if err != nil {
		t.Fatalf("helper wait: %v", err)
	}
	if !state.Success() {
		t.Fatalf("helper exited with %s", state)
	}
	proc.Pid = 0
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
