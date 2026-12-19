//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package filelock

import (
	"errors"
	"fmt"
	"os"
)

var errLockWouldBlock = errors.New("filelock: lock would block")

func lockFile(*os.File) error {
	return fmt.Errorf("filelock: locking is not supported on this platform")
}

func tryLockFile(*os.File) error {
	return fmt.Errorf("filelock: locking is not supported on this platform")
}

func unlockFile(*os.File) error {
	return nil
}
