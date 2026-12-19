// Package filelock provides a same-host advisory exclusive lock on a lock
// file. It serializes cooperating processes or stores that name the same lock
// path on a filesystem that honors advisory locks; it is not leader election,
// distributed fencing, or protection against a process that ignores the lock.
package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrWouldBlock reports that another holder currently owns the lock.
var ErrWouldBlock = errors.New("filelock: lock is busy")

// Lock is one held advisory exclusive lock. Release must be called to unlock
// and close the underlying lock file.
type Lock struct {
	file *os.File
}

// Acquire blocks until an exclusive advisory lock is held on lockPath. It
// creates the parent directory and lock file with 0600 permissions. A lock
// file is left in place after release so future holders coordinate on the
// same inode.
func Acquire(lockPath string) (*Lock, error) {
	if lockPath == "" {
		return nil, fmt.Errorf("filelock: lock path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		return nil, fmt.Errorf("filelock: create lock dir: %w", err)
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("filelock: open lock %s: %w", lockPath, err)
	}
	if err := lockFile(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("filelock: acquire lock %s: %w", lockPath, err)
	}
	return &Lock{file: file}, nil
}

// TryAcquire attempts a non-blocking exclusive advisory lock on lockPath.
// It returns ErrWouldBlock when another holder owns the lock.
func TryAcquire(lockPath string) (*Lock, error) {
	if lockPath == "" {
		return nil, fmt.Errorf("filelock: lock path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		return nil, fmt.Errorf("filelock: create lock dir: %w", err)
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("filelock: open lock %s: %w", lockPath, err)
	}
	if err := tryLockFile(file); err != nil {
		_ = file.Close()
		if errors.Is(err, errLockWouldBlock) {
			return nil, fmt.Errorf("%w: %s", ErrWouldBlock, lockPath)
		}
		return nil, fmt.Errorf("filelock: acquire lock %s: %w", lockPath, err)
	}
	return &Lock{file: file}, nil
}

// Release unlocks and closes the lock file. It is safe to call on a nil lock.
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	file := l.file
	l.file = nil
	unlockErr := unlockFile(file)
	closeErr := file.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
