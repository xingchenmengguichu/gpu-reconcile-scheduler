//go:build windows

package etcd

import (
	"fmt"
	"os"
	"syscall"
)

const processSuspendResume = 0x0800

var (
	ntSuspendProcess = syscall.NewLazyDLL("ntdll.dll").NewProc("NtSuspendProcess")
	ntResumeProcess  = syscall.NewLazyDLL("ntdll.dll").NewProc("NtResumeProcess")
)

func suspendResumeProcess(p *os.Process, proc *syscall.LazyProc, action string) error {
	handle, err := syscall.OpenProcess(processSuspendResume, false, uint32(p.Pid))
	if err != nil {
		return fmt.Errorf("%s: OpenProcess: %w", action, err)
	}
	defer syscall.CloseHandle(handle)
	status, _, _ := proc.Call(uintptr(handle))
	if status != 0 {
		return fmt.Errorf("%s: NTSTATUS 0x%x", action, status)
	}
	return nil
}

func pauseProcess(p *os.Process) error {
	return suspendResumeProcess(p, ntSuspendProcess, "NtSuspendProcess")
}

func resumeProcess(p *os.Process) error {
	return suspendResumeProcess(p, ntResumeProcess, "NtResumeProcess")
}
