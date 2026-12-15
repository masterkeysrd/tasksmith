//go:build windows

package driver

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func prepareDriverCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
	cmd.Cancel = func() error { return cmd.Process.Kill() }
}

func stopDriverDaemon(cmd *exec.Cmd, done <-chan struct{}) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}

	<-done
}
