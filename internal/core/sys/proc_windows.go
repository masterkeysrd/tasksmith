//go:build windows

package sys

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// IsPIDAlive reports whether a process with the given PID appears to exist.
func IsPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}

	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}

	defer func() {
		_ = windows.CloseHandle(h)
	}()

	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}

	return code == uint32(windows.STATUS_PENDING)
}

// DetachSysProcAttr returns process attributes that detach a child into a new
// hidden console process group so background daemon subprocesses (git, rg, etc.)
// never flash visible console windows on Windows.
func DetachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
}
