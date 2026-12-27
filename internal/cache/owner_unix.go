//go:build unix

package cache

import (
	"errors"
	"syscall"
)

// IsAlive reports whether pid refers to a live process. EPERM means the
// process exists but belongs to another user.
func IsAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
