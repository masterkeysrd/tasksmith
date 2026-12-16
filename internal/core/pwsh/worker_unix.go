//go:build !windows

package pwsh

import (
	"os/exec"
	"syscall"
)

func prepareWorkerCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}

	cmd.SysProcAttr.Setpgid = true
}
