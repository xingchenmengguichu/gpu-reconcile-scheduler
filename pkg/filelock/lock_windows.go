//go:build windows

package filelock

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
)

const (
	lockfileExclusiveLock   = 0x00000002
	lockfileFailImmediately = 0x00000001
)

func lockFile(f *os.File) error {
	var overlapped syscall.Overlapped
	r1, _, callErr := procLockFileEx.Call(
		f.Fd(),
		lockfileExclusiveLock,
		0,
		0xffffffff,
		0xffffffff,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	runtime.KeepAlive(&overlapped)
	if r1 == 0 {
		if callErr != nil {
			return fmt.Errorf("LockFileEx: %w", callErr)
		}
		return errors.New("LockFileEx failed")
	}
	return nil
}

func tryLockFile(f *os.File) error {
	var overlapped syscall.Overlapped
	r1, _, callErr := procLockFileEx.Call(
		f.Fd(),
		lockfileExclusiveLock|lockfileFailImmediately,
		0,
		0xffffffff,
		0xffffffff,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	runtime.KeepAlive(&overlapped)
	if r1 == 0 {
		if callErr != nil {
			if errors.Is(callErr, syscall.Errno(33)) || errors.Is(callErr, syscall.Errno(32)) {
				return errLockWouldBlock
			}
			return fmt.Errorf("LockFileEx: %w", callErr)
		}
		return errors.New("LockFileEx failed")
	}
	return nil
}

func unlockFile(f *os.File) error {
	var overlapped syscall.Overlapped
	r1, _, callErr := procUnlockFileEx.Call(
		f.Fd(),
		0,
		0xffffffff,
		0xffffffff,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	runtime.KeepAlive(&overlapped)
	if r1 == 0 {
		if callErr != nil {
			return fmt.Errorf("UnlockFileEx: %w", callErr)
		}
		return errors.New("UnlockFileEx failed")
	}
	return nil
}
