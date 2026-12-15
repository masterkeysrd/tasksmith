//go:build unix

package sys

import (
	"errors"
	"syscall"
)

// IsPIDAlive reports whether a process with the given PID appears to exist.
func IsPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}

	err := syscall.Kill(pid, 0)

	return err == nil || errors.Is(err, syscall.EPERM)
}

// DetachSysProcAttr returns process attributes that start a child in its own
// detached session.
func DetachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setsid: true,
	}
}
