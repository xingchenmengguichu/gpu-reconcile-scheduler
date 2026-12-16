package lease

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrWriterBusy reports that another writer currently holds the journal's
// advisory writer lock.
var ErrWriterBusy = errors.New("lease: writer lock is busy")

var errLockWouldBlock = errors.New("lease: lock would block")

// writerLock is an advisory exclusive lock on a sibling lock file. It
// serializes Store transactions that share a journal on one host or a shared
// filesystem that honors advisory locks; it is not a leader election or a
// distributed fencing protocol.
type writerLock struct {
	file *os.File
}

func acquireWriterLock(journalPath string) (*writerLock, error) {
	if journalPath == "" {
		return nil, fmt.Errorf("lease: journal path is empty")
	}
	lockPath := journalPath + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		return nil, fmt.Errorf("lease: create lock dir: %w", err)
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lease: open writer lock %s: %w", lockPath, err)
	}
	if err := lockFile(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lease: acquire writer lock %s: %w", lockPath, err)
	}
	return &writerLock{file: file}, nil
}

func (l *writerLock) release() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := unlockFile(l.file)
	closeErr := l.file.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

// TryLockWriter attempts a non-blocking exclusive lock on the journal's
// advisory writer lock file. It returns a release function when acquired and
// ErrWriterBusy when another writer holds the lock. It is intended for offline
// backup/restore probes; it does not prove that an idle serve process is
// stopped, so operators must quiesce the writer as documented.
func TryLockWriter(journalPath string) (func() error, error) {
	if journalPath == "" {
		return nil, fmt.Errorf("lease: journal path is empty")
	}
	lockPath := journalPath + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		return nil, fmt.Errorf("lease: create lock dir: %w", err)
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lease: open writer lock %s: %w", lockPath, err)
	}
	if err := tryLockFile(file); err != nil {
		_ = file.Close()
		if errors.Is(err, errLockWouldBlock) {
			return nil, ErrWriterBusy
		}
		return nil, fmt.Errorf("lease: acquire writer lock %s: %w", lockPath, err)
	}
	lock := &writerLock{file: file}
	return lock.release, nil
}
