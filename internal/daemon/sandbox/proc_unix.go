//go:build unix

package sandbox

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type procTree struct {
	proc *os.Process
}

func newProcTree() (*procTree, error) {
	return &procTree{}, nil
}

func (t *procTree) prepareCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}

	cmd.SysProcAttr.Setpgid = true
}

func (t *procTree) attach(proc *os.Process) error {
	t.proc = proc
	return nil
}

func (t *procTree) signal(sig os.Signal) error {
	sysSig, ok := sig.(syscall.Signal)
	if !ok {
		return t.proc.Signal(sig)
	}

	err := syscall.Kill(-t.proc.Pid, sysSig)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}

	return err
}

func (t *procTree) killTree() error {
	err := syscall.Kill(-t.proc.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}

	return err
}

func (t *procTree) close() error {
	return nil
}
