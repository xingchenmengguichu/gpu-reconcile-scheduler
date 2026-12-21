package runtimeconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

func persistTestInitial() State {
	return State{
		ReconcileEnabled: true,
		MarginMiB:        512,
		MaxAgeMillis:     10_000,
		Weights:          scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5},
	}
}

func TestPersistentStoreRestartAndAuditRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runtime-config.json")
	store, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !store.FileBacked() || store.LoadedFromFile() {
		t.Fatalf("new store flags: file_backed=%v loaded=%v", store.FileBacked(), store.LoadedFromFile())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read initial file: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("initial file JSON: %v", err)
	}
	if document["schema_version"] != float64(persistenceSchemaVersion) {
		t.Fatalf("schema_version = %v, want %d", document["schema_version"], persistenceSchemaVersion)
	}
	initialAudit, ok := document["audit"].([]any)
	if !ok || len(initialAudit) != 0 {
		t.Fatalf("initial audit = %v, want empty array", document["audit"])
	}

	margin := int64(256)
	enabled := false
	next, err := store.UpdateWithOptions(
		Patch{MarginMiB: &margin, ReconcileEnabled: &enabled},
		"ops",
		1234,
		UpdateOptions{Reason: "  tuned\nfor test  "},
	)
	if err != nil {
		t.Fatalf("UpdateWithOptions: %v", err)
	}
	if next.Revision != 2 || next.MarginMiB != 256 || next.ReconcileEnabled {
		t.Fatalf("unexpected state after first update: %+v", next)
	}
	weights := WeightsJSON{Interference: 2, Gap: 1, Packing: 0.5}
	next, err = store.Update(Patch{Weights: &weights}, "root", 2345)
	if err != nil {
		t.Fatalf("Update weights: %v", err)
	}
	if next.Revision != 3 {
		t.Fatalf("revision = %d, want 3", next.Revision)
	}

	reopened, err := Open(path, State{MarginMiB: 999, MaxAgeMillis: 1, Weights: scoring.Weights{Interference: 1}})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if !reopened.LoadedFromFile() {
		t.Fatal("reopened store did not report LoadedFromFile")
	}
	snapshot := reopened.Snapshot()
	if snapshot.Revision != 3 || snapshot.MarginMiB != 256 || snapshot.ReconcileEnabled ||
		snapshot.MaxAgeMillis != 10_000 || snapshot.Weights != (scoring.Weights{Interference: 2, Gap: 1, Packing: 0.5}) {
		t.Fatalf("reopened snapshot = %+v", snapshot)
	}
	audit := reopened.Audit()
	if len(audit) != 2 {
		t.Fatalf("reopened audit length = %d, want 2", len(audit))
	}
	if audit[0].Actor != "ops" || audit[0].Revision != 2 || audit[0].Reason != "tuned for test" || audit[0].AtMillis != 1234 {
		t.Fatalf("reopened first audit = %+v", audit[0])
	}
	if len(audit[0].Fields) != 2 || audit[0].Fields[0] != "reconcile_enabled" || audit[0].Fields[1] != "margin_mib" {
		t.Fatalf("reopened first fields = %v", audit[0].Fields)
	}
	if len(audit[0].Changes) != 2 {
		t.Fatalf("reopened first changes = %+v", audit[0].Changes)
	}
	if change := audit[0].Changes[0]; change.Field != "reconcile_enabled" || change.Old != true || change.New != false {
		t.Fatalf("reopened reconcile change = %#v", change)
	}
	if change := audit[0].Changes[1]; change.Field != "margin_mib" || change.Old != int64(512) || change.New != int64(256) {
		t.Fatalf("reopened margin change = %#v (old %T new %T)", change, change.Old, change.New)
	}
	if audit[1].Actor != "root" || audit[1].Revision != 3 || len(audit[1].Changes) != 1 {
		t.Fatalf("reopened second audit = %+v", audit[1])
	}
	if oldWeights, ok := audit[1].Changes[0].Old.(WeightsJSON); !ok || oldWeights != (WeightsJSON{Interference: 1, Gap: 1, Packing: 0.5}) {
		t.Fatalf("reopened old weights = %#v", audit[1].Changes[0].Old)
	}
	if newWeights, ok := audit[1].Changes[0].New.(WeightsJSON); !ok || newWeights != weights {
		t.Fatalf("reopened new weights = %#v", audit[1].Changes[0].New)
	}

	nextMargin := int64(128)
	next, err = reopened.Update(Patch{MarginMiB: &nextMargin}, "ops", 3000)
	if err != nil {
		t.Fatalf("update after reload: %v", err)
	}
	if next.Revision != 4 {
		t.Fatalf("revision after reload = %d, want 4", next.Revision)
	}
	reopenedAgain, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("second reopen: %v", err)
	}
	if got := reopenedAgain.Snapshot(); got.Revision != 4 || got.MarginMiB != 128 || len(reopenedAgain.Audit()) != 3 {
		t.Fatalf("second reopen state = %+v audit=%d", got, len(reopenedAgain.Audit()))
	}
}

func TestOpenRejectsInvalidPersistedFiles(t *testing.T) {
	dir := t.TempDir()
	seedPath := filepath.Join(dir, "seed.json")
	seed, err := Open(seedPath, persistTestInitial())
	if err != nil {
		t.Fatal(err)
	}
	margin := int64(256)
	if _, err := seed.Update(Patch{MarginMiB: &margin}, "ops", 1); err != nil {
		t.Fatal(err)
	}
	enabled := false
	if _, err := seed.Update(Patch{ReconcileEnabled: &enabled}, "ops", 2); err != nil {
		t.Fatal(err)
	}
	baseData, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	clone := func() map[string]any {
		var copyMap map[string]any
		if err := json.Unmarshal(baseData, &copyMap); err != nil {
			t.Fatal(err)
		}
		return copyMap
	}
	marshal := func(doc map[string]any) []byte {
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	cases := map[string][]byte{
		"corrupt json":               []byte(`{"schema_version":1,`),
		"empty file":                 []byte(``),
		"truncated":                  baseData[:len(baseData)/2],
		"trailing object":            append(append([]byte(nil), baseData...), []byte(`{}`)...),
		"non object":                 []byte(`[]`),
		"oversized":                  bytes.Repeat([]byte(" "), maxPersistedFileBytes+1),
		"duplicate state":            duplicatePersistedField(t, baseData, `"state":`, `"state":{},"state":`),
		"duplicate audit":            duplicatePersistedField(t, baseData, `"audit":`, `"audit":[],"audit":`),
		"duplicate nested state key": duplicatePersistedField(t, baseData, `"margin_mib":`, `"margin_mib":0,"margin_mib":`),
		"unknown top field": func() []byte {
			doc := clone()
			doc["extra"] = true
			return marshal(doc)
		}(),
		"missing schema version": func() []byte {
			doc := clone()
			delete(doc, "schema_version")
			return marshal(doc)
		}(),
		"unsupported schema version": func() []byte {
			doc := clone()
			doc["schema_version"] = 2
			return marshal(doc)
		}(),
		"missing state": func() []byte {
			doc := clone()
			delete(doc, "state")
			return marshal(doc)
		}(),
		"unknown state field": func() []byte {
			doc := clone()
			doc["state"].(map[string]any)["extra"] = 1
			return marshal(doc)
		}(),
		"missing weights": func() []byte {
			doc := clone()
			delete(doc["state"].(map[string]any), "weights")
			return marshal(doc)
		}(),
		"unknown weights field": func() []byte {
			doc := clone()
			doc["state"].(map[string]any)["weights"].(map[string]any)["extra"] = 1
			return marshal(doc)
		}(),
		"missing weight key": func() []byte {
			doc := clone()
			delete(doc["state"].(map[string]any)["weights"].(map[string]any), "packing")
			return marshal(doc)
		}(),
		"negative margin": func() []byte {
			doc := clone()
			doc["state"].(map[string]any)["margin_mib"] = -1
			return marshal(doc)
		}(),
		"negative max age": func() []byte {
			doc := clone()
			doc["state"].(map[string]any)["max_age_ms"] = -1
			return marshal(doc)
		}(),
		"zero weights": func() []byte {
			doc := clone()
			doc["state"].(map[string]any)["weights"] = map[string]any{"interference": 0, "gap": 0, "packing": 0}
			return marshal(doc)
		}(),
		"missing revision": func() []byte {
			doc := clone()
			delete(doc["state"].(map[string]any), "revision")
			return marshal(doc)
		}(),
		"zero revision": func() []byte {
			doc := clone()
			doc["state"].(map[string]any)["revision"] = 0
			return marshal(doc)
		}(),
		"missing audit": func() []byte {
			doc := clone()
			delete(doc, "audit")
			return marshal(doc)
		}(),
		"audit null": func() []byte {
			doc := clone()
			doc["audit"] = nil
			return marshal(doc)
		}(),
		"unknown audit field": func() []byte {
			doc := clone()
			doc["audit"].([]any)[0].(map[string]any)["extra"] = true
			return marshal(doc)
		}(),
		"invalid audit actor": func() []byte {
			doc := clone()
			doc["audit"].([]any)[0].(map[string]any)["actor"] = "bad actor"
			return marshal(doc)
		}(),
		"non monotonic audit": func() []byte {
			doc := clone()
			entries := doc["audit"].([]any)
			entries[1].(map[string]any)["revision"] = entries[0].(map[string]any)["revision"]
			return marshal(doc)
		}(),
		"non contiguous audit": func() []byte {
			doc := clone()
			entries := doc["audit"].([]any)
			entries[0].(map[string]any)["revision"] = 1
			return marshal(doc)
		}(),
		"last audit mismatch": func() []byte {
			doc := clone()
			entries := doc["audit"].([]any)
			entries[1].(map[string]any)["revision"] = 4
			doc["state"].(map[string]any)["revision"] = 4
			return marshal(doc)
		}(),
		"empty audit fields": func() []byte {
			doc := clone()
			doc["audit"].([]any)[0].(map[string]any)["fields"] = []any{}
			return marshal(doc)
		}(),
		"unknown audit field name": func() []byte {
			doc := clone()
			doc["audit"].([]any)[0].(map[string]any)["fields"] = []any{"bogus"}
			doc["audit"].([]any)[0].(map[string]any)["changes"] = []any{}
			return marshal(doc)
		}(),
		"duplicate audit field": func() []byte {
			doc := clone()
			doc["audit"].([]any)[0].(map[string]any)["fields"] = []any{"margin_mib", "margin_mib"}
			return marshal(doc)
		}(),
		"change field not listed": func() []byte {
			doc := clone()
			entry := doc["audit"].([]any)[0].(map[string]any)
			entry["fields"] = []any{"reconcile_enabled"}
			return marshal(doc)
		}(),
		"wrong change old type": func() []byte {
			doc := clone()
			changes := doc["audit"].([]any)[0].(map[string]any)["changes"].([]any)
			changes[0].(map[string]any)["old"] = "oops"
			return marshal(doc)
		}(),
		"null change new": func() []byte {
			doc := clone()
			changes := doc["audit"].([]any)[0].(map[string]any)["changes"].([]any)
			changes[0].(map[string]any)["new"] = nil
			return marshal(doc)
		}(),
		"missing weights change key": func() []byte {
			doc := clone()
			changes := doc["audit"].([]any)[1].(map[string]any)["changes"].([]any)
			changes[0].(map[string]any)["old"] = map[string]any{"interference": 1, "gap": 1}
			return marshal(doc)
		}(),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "runtime-config.json")
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			before := append([]byte(nil), content...)
			if _, err := Open(path, persistTestInitial()); err == nil {
				t.Fatal("Open accepted invalid persisted file")
			} else if !errors.Is(err, ErrInvalidFile) {
				t.Fatalf("Open error = %v, want ErrInvalidFile", err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("failed Open modified the persisted file")
			}
		})
	}
}

func TestPersistentUpdateFailureLeavesMemoryConsistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	store, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatal(err)
	}
	margin := int64(256)
	if _, err := store.Update(Patch{MarginMiB: &margin}, "ops", 1); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	nextMargin := int64(128)
	if _, err := store.Update(Patch{MarginMiB: &nextMargin}, "ops", 2); err == nil {
		t.Fatal("Update succeeded despite storage failure")
	} else if !errors.Is(err, ErrPersistence) || errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("Update error = %v, want ErrPersistence without ErrCommitUncertain", err)
	}
	snapshot := store.Snapshot()
	if snapshot.Revision != 2 || snapshot.MarginMiB != 256 {
		t.Fatalf("failed update changed in-memory state: %+v", snapshot)
	}
	if audit := store.Audit(); len(audit) != 1 || audit[0].Actor != "ops" || audit[0].Revision != 2 {
		t.Fatalf("failed update changed audit: %+v", audit)
	}
	if _, err := store.Reload(); err == nil || !errors.Is(err, ErrPersistence) {
		t.Fatalf("Reload error = %v, want ErrPersistence", err)
	}
	if got := store.Snapshot(); got != snapshot {
		t.Fatalf("failed Reload changed state: %+v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	next, err := store.Update(Patch{MarginMiB: &nextMargin}, "ops", 3)
	if err != nil {
		t.Fatalf("update after storage recovery: %v", err)
	}
	if next.Revision != 3 || next.MarginMiB != 128 {
		t.Fatalf("unexpected state after recovery: %+v", next)
	}
	reopened, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Snapshot(); got.Revision != 3 || got.MarginMiB != 128 || len(reopened.Audit()) != 2 {
		t.Fatalf("reopened after recovery = %+v audit=%d", got, len(reopened.Audit()))
	}
}

func TestOpenInitialWriteFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(blocker, "runtime-config.json")
	if _, err := Open(path, persistTestInitial()); err == nil || !errors.Is(err, ErrPersistence) {
		t.Fatalf("Open error = %v, want ErrPersistence", err)
	}
}

func TestOpenValidatesInitialAndPath(t *testing.T) {
	if _, err := Open("", persistTestInitial()); err == nil {
		t.Fatal("Open accepted empty path")
	}
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	invalid := persistTestInitial()
	invalid.MarginMiB = -1
	if _, err := Open(path, invalid); err == nil {
		t.Fatal("Open accepted invalid initial state")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid initial Open created file: %v", err)
	}
	store := mustNewStore(t, persistTestInitial())
	if store.FileBacked() || store.LoadedFromFile() {
		t.Fatal("New reported file-backed state")
	}
	if _, err := store.Reload(); err == nil {
		t.Fatal("Reload accepted an in-memory store")
	}
}

func TestConcurrentPersistentUpdatesReloadAndReaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	store, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatal(err)
	}
	const workers = 12
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, workers*3)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(value int64) {
			defer wg.Done()
			<-start
			margin := value
			if _, err := store.Update(Patch{MarginMiB: &margin}, "worker", value); err != nil {
				errCh <- err
			}
		}(int64(i + 1))
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 10; j++ {
				if _, err := store.Reload(); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 10; j++ {
				reopened, err := Open(path, persistTestInitial())
				if err != nil {
					errCh <- err
					return
				}
				if reopened.Snapshot().Revision < 1 {
					errCh <- errors.New("reader observed invalid revision")
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent operation failed: %v", err)
	}
	state := store.Snapshot()
	if state.Revision != workers+1 {
		t.Fatalf("revision = %d, want %d", state.Revision, workers+1)
	}
	if len(store.Audit()) != workers {
		t.Fatalf("audit entries = %d, want %d", len(store.Audit()), workers)
	}
	reopened, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Snapshot() != state || len(reopened.Audit()) != workers {
		t.Fatalf("persisted final state = %+v audit=%d, want %+v audit=%d", reopened.Snapshot(), len(reopened.Audit()), state, workers)
	}
	for i, entry := range reopened.Audit() {
		if entry.Revision != int64(i+2) || entry.Actor != "worker" {
			t.Fatalf("audit[%d] = %+v", i, entry)
		}
	}
}

func TestPersistedErrorDoesNotContainSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	secret := "super-secret-token-9f3a"
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"extra":"`+secret+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, persistTestInitial()); err == nil {
		t.Fatal("Open accepted unknown field")
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked secret content: %v", err)
	}
}

func duplicatePersistedField(t *testing.T, base []byte, target, replacement string) []byte {
	t.Helper()
	var compact bytes.Buffer
	if err := json.Compact(&compact, base); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(compact.Bytes(), []byte(target)) {
		t.Fatalf("compact output does not contain %s", target)
	}
	return bytes.Replace(compact.Bytes(), []byte(target), []byte(replacement), 1)
}

func TestUpdateCommitUncertainKeepsCommittedStateAndAudit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	store, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatal(err)
	}
	restore := setSyncDirectoryForTest(func(string) error {
		return errors.New("injected directory fsync failure")
	})
	t.Cleanup(restore)

	nextMargin := int64(256)
	next, err := store.Update(Patch{MarginMiB: &nextMargin}, "ops", 2)
	if err == nil {
		t.Fatal("Update succeeded despite directory sync failure")
	}
	if !errors.Is(err, ErrPersistence) || !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("Update error = %v, want ErrPersistence and ErrCommitUncertain", err)
	}
	if next.Revision != 2 || next.MarginMiB != 256 {
		t.Fatalf("returned committed state = %+v, want revision 2 margin 256", next)
	}
	if snapshot := store.Snapshot(); snapshot != next {
		t.Fatalf("in-memory state = %+v, want committed %+v", snapshot, next)
	}
	audit := store.Audit()
	if len(audit) != 1 || audit[0].Revision != 2 || audit[0].Actor != "ops" {
		t.Fatalf("audit = %+v, want one committed entry", audit)
	}
	// The renamed file and Reload both expose the same committed revision.
	if state, err := store.Reload(); err != nil || state != next {
		t.Fatalf("Reload = (%+v, %v), want (%+v, nil)", state, err, next)
	}
	reopened, err := Open(path, persistTestInitial())
	if err != nil {
		t.Fatalf("reopen after commit uncertain: %v", err)
	}
	if got := reopened.Snapshot(); got != next || len(reopened.Audit()) != 1 {
		t.Fatalf("reopened = %+v audit=%d, want %+v audit=1", got, len(reopened.Audit()), next)
	}

	restore()
	nextMargin = 128
	next, err = store.Update(Patch{MarginMiB: &nextMargin}, "ops", 3)
	if err != nil {
		t.Fatalf("update after sync recovery: %v", err)
	}
	if next.Revision != 3 || next.MarginMiB != 128 {
		t.Fatalf("state after recovery = %+v", next)
	}
}

func TestOpenInitialCommitUncertain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	restore := setSyncDirectoryForTest(func(string) error {
		return errors.New("injected directory fsync failure")
	})
	t.Cleanup(restore)
	if store, err := Open(path, persistTestInitial()); err == nil || store != nil {
		t.Fatalf("Open = (%v, %v), want error on commit uncertain", store, err)
	} else if !errors.Is(err, ErrPersistence) || !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("Open error = %v, want ErrPersistence and ErrCommitUncertain", err)
	}
	restore()
	reopened, err := Open(path, State{
		MarginMiB:    999,
		MaxAgeMillis: 1,
		Weights:      scoring.Weights{Interference: 1},
	})
	if err != nil {
		t.Fatalf("reopen after commit uncertain initial write: %v", err)
	}
	if got := reopened.Snapshot(); got.Revision != 1 || got.MarginMiB != persistTestInitial().MarginMiB {
		t.Fatalf("reopened initial state = %+v", got)
	}
}

func TestReadPersistedFileBoundsReadAndReloadOversized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-config.json")
	if err := os.WriteFile(path, bytes.Repeat([]byte(" "), maxPersistedFileBytes+100), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readPersistedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != maxPersistedFileBytes+1 {
		t.Fatalf("bounded read length = %d, want %d", len(data), maxPersistedFileBytes+1)
	}
	if store, err := Open(path, persistTestInitial()); err == nil || !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("Open oversized = (%v, %v), want ErrInvalidFile", store, err)
	}

	okPath := filepath.Join(t.TempDir(), "ok.json")
	store, err := Open(okPath, persistTestInitial())
	if err != nil {
		t.Fatal(err)
	}
	before := store.Snapshot()
	if err := os.WriteFile(okPath, bytes.Repeat([]byte(" "), maxPersistedFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reload(); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("Reload oversized error = %v, want ErrInvalidFile", err)
	}
	if got := store.Snapshot(); got != before {
		t.Fatalf("failed oversized Reload changed state: %+v", got)
	}
}
