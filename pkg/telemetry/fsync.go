package telemetry

import (
	"os"
	"runtime"
)

// syncDir fsyncs a directory after an atomic rename. Windows does not support
// directory fsync; production collectors write on Linux.
func syncDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
