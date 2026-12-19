package runtimeconfig

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestPersistentStoresRejectStaleRevisionAndKeepAuditContinuity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	first, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("Open first: %v", err)
	}
	second, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("Open second: %v", err)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("lock file was not created: %v", err)
	}

	margin := int64(256)
	updated, err := first.Update(Patch{MarginMiB: &margin}, "first", 10)
	if err != nil {
		t.Fatalf("first Update: %v", err)
	}
	if updated.Revision != 2 || updated.MarginMiB != 256 {
		t.Fatalf("first Update state = %+v", updated)
	}

	// The second store still holds revision 1 in memory. Even without an
	// explicit precondition it must not overwrite the newer persisted revision.
	enabled := false
	if _, err := second.Update(Patch{ReconcileEnabled: &enabled}, "second", 20); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale Update error = %v, want ErrRevisionConflict", err)
	}
	if got := second.Snapshot(); got.Revision != 1 || got.MarginMiB != 512 || !got.ReconcileEnabled {
		t.Fatalf("stale Update changed in-memory state: %+v", got)
	}
	if got := second.Audit(); len(got) != 0 {
		t.Fatalf("stale Update changed audit: %+v", got)
	}
	expectedStale := int64(1)
	if _, err := second.UpdateWithOptions(
		Patch{ReconcileEnabled: &enabled},
		"second",
		21,
		UpdateOptions{ExpectedRevision: &expectedStale},
	); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale expected Update error = %v, want ErrRevisionConflict", err)
	}

	reopened, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("reopen after stale write: %v", err)
	}
	if got := reopened.Snapshot(); got.Revision != 2 || got.MarginMiB != 256 || !got.ReconcileEnabled {
		t.Fatalf("reopened state = %+v, want first update preserved", got)
	}
	if got := reopened.Audit(); len(got) != 1 || got[0].Actor != "first" || got[0].Revision != 2 {
		t.Fatalf("reopened audit = %+v, want first audit only", got)
	}

	reloaded, err := second.Reload()
	if err != nil {
		t.Fatalf("second Reload: %v", err)
	}
	if reloaded.Revision != 2 || reloaded.MarginMiB != 256 || !reloaded.ReconcileEnabled {
		t.Fatalf("second Reload state = %+v", reloaded)
	}
	expected := int64(2)
	next, err := second.UpdateWithOptions(
		Patch{ReconcileEnabled: &enabled},
		"second",
		30,
		UpdateOptions{ExpectedRevision: &expected},
	)
	if err != nil {
		t.Fatalf("second Update after Reload: %v", err)
	}
	if next.Revision != 3 || next.MarginMiB != 256 || next.ReconcileEnabled {
		t.Fatalf("second Update state = %+v", next)
	}

	reopened, err = Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("reopen after second update: %v", err)
	}
	audit := reopened.Audit()
	if len(audit) != 2 {
		t.Fatalf("audit length = %d, want 2: %+v", len(audit), audit)
	}
	if audit[0].Actor != "first" || audit[0].Revision != 2 || audit[1].Actor != "second" || audit[1].Revision != 3 {
		t.Fatalf("audit continuity = %+v, want first rev2 then second rev3", audit)
	}
	if len(audit[1].Changes) != 1 || audit[1].Changes[0].Field != "reconcile_enabled" ||
		audit[1].Changes[0].Old != true || audit[1].Changes[0].New != false {
		t.Fatalf("second audit changes = %+v", audit[1].Changes)
	}
}

func TestPersistentStoresConcurrentUpdateSingleWinner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	const storesCount = 4
	stores := make([]*Store, 0, storesCount)
	for i := 0; i < storesCount; i++ {
		store, err := Open(path, persistTestInitial())
		if err != nil {
			t.Fatalf("Open store %d: %v", i, err)
		}
		stores = append(stores, store)
	}
	start := make(chan struct{})
	type result struct {
		value int64
		err   error
	}
	results := make(chan result, storesCount)
	var wg sync.WaitGroup
	for i, store := range stores {
		wg.Add(1)
		go func(i int, store *Store) {
			defer wg.Done()
			<-start
			value := int64(100 + i)
			_, err := store.Update(Patch{MarginMiB: &value}, fmt.Sprintf("store-%d", i), int64(i))
			results <- result{value: value, err: err}
		}(i, store)
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	conflicts := 0
	winner := int64(0)
	for res := range results {
		switch {
		case res.err == nil:
			successes++
			winner = res.value
		case errors.Is(res.err, ErrRevisionConflict):
			conflicts++
		default:
			t.Fatalf("unexpected Update error: %v", res.err)
		}
	}
	if successes != 1 || conflicts != storesCount-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1 and %d", successes, conflicts, storesCount-1)
	}
	reopened, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got := reopened.Snapshot(); got.Revision != 2 || got.MarginMiB != winner {
		t.Fatalf("persisted state = %+v, want revision 2 margin %d", got, winner)
	}
	if got := reopened.Audit(); len(got) != 1 || got[0].Revision != 2 {
		t.Fatalf("persisted audit = %+v, want one revision-2 entry", got)
	}
}

func TestPersistentUpdateRejectsSameRevisionDivergence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	store, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	modified := bytes.Replace(data, []byte(`"margin_mib": 512`), []byte(`"margin_mib": 256`), 1)
	if bytes.Equal(data, modified) {
		t.Fatalf("test could not locate margin_mib in persisted document: %s", data)
	}
	if err := os.WriteFile(path, modified, 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	newMargin := int64(128)
	if _, err := store.Update(Patch{MarginMiB: &newMargin}, "ops", 1); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("Update error = %v, want ErrRevisionConflict for same-revision divergence", err)
	}
	if got := store.Snapshot(); got.Revision != 1 || got.MarginMiB != 512 {
		t.Fatalf("failed Update changed memory: %+v", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("failed Update modified the diverged persisted file")
	}
}

func TestPersistentUpdateRejectsCorruptDiskWithoutOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	store, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	corrupt := []byte(`{"schema_version":1,"state":`)
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	margin := int64(128)
	if _, err := store.Update(Patch{MarginMiB: &margin}, "ops", 1); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("Update error = %v, want ErrInvalidFile", err)
	}
	if got := store.Snapshot(); got.Revision != 1 || got.MarginMiB != 512 {
		t.Fatalf("failed Update changed memory: %+v", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, corrupt) {
		t.Fatalf("failed Update overwrote corrupt file: %q", after)
	}
}

func TestRuntimeConfigLockHelper(t *testing.T) {
	if os.Getenv("RUNTIMECONFIG_LOCK_HELPER") != "1" {
		t.Skip("helper process only")
	}
	workDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("helper getwd: %v", err)
	}
	path := filepath.Join(workDir, "runtime-config.json")
	lock, err := acquirePersistencePathLock(path)
	if err != nil {
		t.Fatalf("helper acquire: %v", err)
	}
	defer func() { _ = lock.release() }()
	if err := os.WriteFile(filepath.Join(workDir, "runtime-lock-ready"), []byte("ready"), 0o600); err != nil {
		t.Fatalf("helper ready marker: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(workDir, "runtime-lock-release")); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("helper timed out waiting for release marker")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRuntimeConfigPersistentLockBlocksAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runtime-config.json")
	store, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	proc, err := os.StartProcess(
		executable,
		[]string{executable, "-test.run=^TestRuntimeConfigLockHelper$"},
		&os.ProcAttr{
			Dir:   dir,
			Env:   append(os.Environ(), "RUNTIMECONFIG_LOCK_HELPER=1"),
			Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		},
	)
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		if proc.Pid != 0 {
			_ = proc.Kill()
			_, _ = proc.Wait()
		}
	}()
	waitForRuntimeLockFile(t, filepath.Join(dir, "runtime-lock-ready"), 10*time.Second)

	type result struct {
		state State
		err   error
	}
	updated := make(chan result, 1)
	go func() {
		margin := int64(128)
		state, err := store.Update(Patch{MarginMiB: &margin}, "parent", 10)
		updated <- result{state: state, err: err}
	}()
	select {
	case res := <-updated:
		t.Fatalf("Update completed while helper held the path lock: state=%+v err=%v", res.state, res.err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(filepath.Join(dir, "runtime-lock-release"), []byte("release"), 0o600); err != nil {
		t.Fatalf("release marker: %v", err)
	}
	select {
	case res := <-updated:
		if res.err != nil {
			t.Fatalf("Update after release: %v", res.err)
		}
		if res.state.Revision != 2 || res.state.MarginMiB != 128 {
			t.Fatalf("Update after release state = %+v", res.state)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Update did not proceed after cross-process lock release")
	}
	state, err := proc.Wait()
	if err != nil {
		t.Fatalf("helper wait: %v", err)
	}
	if !state.Success() {
		t.Fatalf("helper exited with %s", state)
	}
	proc.Pid = 0
	reopened, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("reopen after cross-process update: %v", err)
	}
	if got := reopened.Snapshot(); got.Revision != 2 || got.MarginMiB != 128 {
		t.Fatalf("persisted state after cross-process update = %+v", got)
	}
}

func waitForRuntimeLockFile(t *testing.T, path string, timeout time.Duration) {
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
