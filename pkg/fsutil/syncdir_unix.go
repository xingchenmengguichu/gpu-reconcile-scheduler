//go:build !windows

// Package fsutil provides small filesystem durability helpers shared by the
// single-writer JSON stores.
package fsutil

import "os"

// SyncDir fsyncs a directory after an atomic rename so the new directory entry
// is durable. The directory must exist.
func SyncDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
