//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	kernel32Library           = syscall.NewLazyDLL("kernel32.dll")
	getProcessHandleCountProc = kernel32Library.NewProc("GetProcessHandleCount")
)

func platformOpenFileDescriptorCount() (int, bool) {
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, false
	}
	var count uint32
	result, _, _ := getProcessHandleCountProc.Call(uintptr(process), uintptr(unsafe.Pointer(&count)))
	if result == 0 {
		return 0, false
	}
	return int(count), true
}
