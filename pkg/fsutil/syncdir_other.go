//go:build windows

package fsutil

// SyncDir is a no-op on Windows, where directory handles cannot be flushed
// with os.File.Sync in the same way. Callers still fsync the temporary file
// before the atomic replace.
func SyncDir(string) error { return nil }
