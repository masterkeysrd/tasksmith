//go:build unix

package driver

import (
	"os/exec"
	"syscall"
	"time"
)

func prepareDriverCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

func stopDriverDaemon(cmd *exec.Cmd, done <-chan struct{}) {
	pid := cmd.Process.Pid
	if err := syscall.Kill(-pid, syscall.SIGTERM); err == nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}

		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}

	<-done
}
