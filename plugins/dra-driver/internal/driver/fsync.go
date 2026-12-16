package driver

import (
	"os"
	"runtime"
)

// syncDir fsyncs a directory after a rename or removal so the directory entry
// survives a host crash. Windows does not support directory fsync; local tests
// run there while production nodes are Linux.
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
