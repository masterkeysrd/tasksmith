//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"golang.org/x/sys/windows"
)

type procTree struct {
	mu       sync.Mutex
	job      windows.Handle
	proc     *os.Process
	closed   bool
	attached bool
}

func newProcTree() (*procTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("sandbox: create job object: %w", err)
	}

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE

	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("sandbox: configure job object: %w", err)
	}

	return &procTree{job: job}, nil
}

func (t *procTree) prepareCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}

	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
}

func (t *procTree) attach(proc *os.Process) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.proc = proc
	if t.job == 0 {
		return nil
	}

	h, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(proc.Pid),
	)
	if err != nil {
		if !sys.IsPIDAlive(proc.Pid) {
			return nil
		}

		return fmt.Errorf("sandbox: open process %d for job assignment: %w", proc.Pid, err)
	}

	defer func() {
		_ = windows.CloseHandle(h)
	}()

	if err := windows.AssignProcessToJobObject(t.job, h); err != nil {
		if !sys.IsPIDAlive(proc.Pid) {
			return nil
		}

		return fmt.Errorf("sandbox: assign process %d to job object: %w", proc.Pid, err)
	}

	t.attached = true

	return nil
}

func (t *procTree) signal(sig os.Signal) error {
	if sig == os.Kill || sig == syscall.SIGKILL || sig == syscall.SIGTERM {
		t.mu.Lock()
		closed := t.closed
		t.mu.Unlock()

		if closed {
			return os.ErrProcessDone
		}

		return t.killTree()
	}

	t.mu.Lock()
	proc := t.proc
	closed := t.closed
	t.mu.Unlock()

	if closed || proc == nil {
		return os.ErrProcessDone
	}

	return proc.Signal(sig)
}

func (t *procTree) killTree() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return nil
	}

	if t.job != 0 && t.attached {
		if err := windows.TerminateJobObject(t.job, 1); err == nil {
			return nil
		}
	}

	if t.proc != nil {
		err := t.proc.Kill()
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}

		return err
	}

	return nil
}

func (t *procTree) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return nil
	}

	t.closed = true
	if t.job != 0 {
		err := windows.CloseHandle(t.job)
		t.job = 0

		return err
	}

	return nil
}
