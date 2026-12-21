package main

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/filelock"
)

// acquireWriterLocks takes non-blocking same-host advisory locks for the
// reservation queue and notification outbox. The controller is the single
// writer for both files; a second process fails fast instead of overwriting
// newer state. The locks are advisory and do not provide distributed fencing.
func acquireWriterLocks(paths ...string) ([]*filelock.Lock, error) {
	seen := make(map[string]struct{}, len(paths))
	locks := make([]*filelock.Lock, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			return nil, fmt.Errorf("reservation-controller: empty writer lock path")
		}
		lockPath := path + ".writer.lock"
		if _, duplicate := seen[lockPath]; duplicate {
			continue
		}
		seen[lockPath] = struct{}{}
		lock, err := filelock.TryAcquire(lockPath)
		if err != nil {
			releaseLocks(locks)
			return nil, fmt.Errorf("writer lock %s: %w", lockPath, err)
		}
		locks = append(locks, lock)
	}
	return locks, nil
}

func releaseLocks(locks []*filelock.Lock) {
	for i := len(locks) - 1; i >= 0; i-- {
		_ = locks[i].Release()
	}
}
