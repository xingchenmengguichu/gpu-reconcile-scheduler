package operations

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
)

func concurrentRecord(id string) Record {
	return Record{
		ID:          id,
		Source:      "cli",
		Action:      "alert.request",
		Command:     "alerts request",
		Target:      "alert-test",
		StartedAtMS: 1700000000000,
		Status:      "ok",
	}
}

func TestAppendConcurrentWritersProduceValidJSONLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations.jsonl")
	const writers = 6
	const perWriter = 10
	var waitGroup sync.WaitGroup
	failures := make(chan error, writers*perWriter)
	for writer := 0; writer < writers; writer++ {
		waitGroup.Add(1)
		go func(index int) {
			defer waitGroup.Done()
			for item := 0; item < perWriter; item++ {
				record := concurrentRecord(fmt.Sprintf("worker-%d-%d", index, item))
				if err := Append(path, record, DefaultMaxLogBytes); err != nil {
					failures <- err
				}
			}
		}(writer)
	}
	waitGroup.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent append: %v", err)
	}
	records, err := Read(path)
	if err != nil {
		t.Fatalf("read concurrent log: %v", err)
	}
	if len(records) != writers*perWriter {
		t.Fatalf("records = %d, want %d", len(records), writers*perWriter)
	}
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		if _, duplicate := seen[record.ID]; duplicate {
			t.Fatalf("duplicate record id %s", record.ID)
		}
		seen[record.ID] = struct{}{}
	}
}

func TestAppendWaitsForAdvisoryFileLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations.jsonl")
	lock, err := filelock.Acquire(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- Append(path, concurrentRecord("locked-record"), DefaultMaxLogBytes)
	}()
	select {
	case err := <-done:
		_ = lock.Release()
		t.Fatalf("append proceeded while lock was held: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("append after lock release: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("append did not proceed after lock release")
	}
	records, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != "locked-record" {
		t.Fatalf("records = %+v", records)
	}
}
