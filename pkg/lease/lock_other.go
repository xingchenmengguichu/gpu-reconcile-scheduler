//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package lease

import (
	"fmt"
	"os"
)

func lockFile(*os.File) error {
	return fmt.Errorf("lease: writer locking is not supported on this platform")
}

func tryLockFile(*os.File) error {
	return fmt.Errorf("lease: writer locking is not supported on this platform")
}

func unlockFile(*os.File) error {
	return nil
}
