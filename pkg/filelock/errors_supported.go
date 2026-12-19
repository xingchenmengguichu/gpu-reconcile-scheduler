//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows

package filelock

import "errors"

var errLockWouldBlock = errors.New("filelock: lock would block")
