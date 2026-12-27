//go:build windows

package cache

import "syscall"

const processQueryLimitedInformation = 0x1000

// IsAlive reports whether pid refers to a live process.
func IsAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	_ = syscall.CloseHandle(h)
	return true
}
