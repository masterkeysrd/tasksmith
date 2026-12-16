//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"golang.org/x/sys/windows"
)

const procThreadAttributeSecurityCapabilities uintptr = 0x00020009

type winSecurityCapabilities struct {
	AppContainerSid *windows.SID
	Capabilities    *windows.SIDAndAttributes
	CapabilityCount uint32
	Reserved        uint32
}

func (p *sandboxProc) startPreparedExec(
	inv *preparedInvocation,
	stdin io.Reader,
	stdout, stderr io.Writer,
) (*sandboxProcess, error) {
	if p.s.mode != ModeNative || inv.unsandboxed {
		return p.startStdExecCmd(inv.resolvedBin, inv.args, inv, stdin, stdout, stderr)
	}

	return p.startAppContainerExec(inv, stdin, stdout, stderr)
}

func (p *sandboxProc) startPreparedStream(inv *preparedInvocation) (*sandboxProcess, error) {
	if p.s.mode != ModeNative || inv.unsandboxed {
		return p.startStdStreamCmd(inv.resolvedBin, inv.args, inv)
	}

	return p.startAppContainerStream(inv)
}

func (p *sandboxProc) startAppContainerExec(
	inv *preparedInvocation,
	stdin io.Reader,
	stdout, stderr io.Writer,
) (*sandboxProcess, error) {
	launchBin, launchArgs, sid, capSID, err := p.s.native.win.prepareCommand(
		p.s,
		inv.resolvedBin,
		inv.args,
		inv.readOnly,
	)
	if err != nil {
		return nil, err
	}

	pipes, err := createChildStdioPipes()
	if err != nil {
		return nil, err
	}

	start := time.Now()

	pi, err := launchAppContainerSuspended(launchBin, launchArgs, inv.targetDir, inv.envSlice, sid, capSID, pipes)
	pipes.closeChildEnds()

	if err != nil {
		pipes.closeParentEnds()
		return nil, err
	}

	if err := inv.tree.attachHandle(pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		pipes.closeParentEnds()

		return nil, err
	}

	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = inv.tree.killTree()
		_ = windows.CloseHandle(pi.Thread)
		inv.tree.clearProcHandle()
		_ = windows.CloseHandle(pi.Process)
		pipes.closeParentEnds()

		return nil, fmt.Errorf("sandbox: resume appcontainer thread: %w", err)
	}

	_ = windows.CloseHandle(pi.Thread)

	stdinFile := os.NewFile(uintptr(pipes.wStdin), "appcontainer-stdin")
	stdoutFile := os.NewFile(uintptr(pipes.rStdout), "appcontainer-stdout")
	stderrFile := os.NewFile(uintptr(pipes.rStderr), "appcontainer-stderr")

	if stdin != nil {
		go func() {
			defer func() { _ = stdinFile.Close() }()
			_, _ = io.Copy(stdinFile, stdin)
		}()
	} else {
		_ = stdinFile.Close()
	}

	outW, errW := wrapSharedWriters(stdout, stderr)

	var ioWG sync.WaitGroup

	ioWG.Add(2)

	go func() {
		defer ioWG.Done()
		_, _ = io.Copy(outW, stdoutFile)
	}()

	go func() {
		defer ioWG.Done()
		_, _ = io.Copy(errW, stderrFile)
	}()

	runner := &winAppContainerRunner{
		tree:        inv.tree,
		procHandle:  pi.Process,
		ioWG:        &ioWG,
		closeOnWait: []io.Closer{stdoutFile, stderrFile},
	}

	return &sandboxProcess{
		p:      p,
		runner: runner,
		tree:   inv.tree,
		pid:    int(pi.ProcessId),
		start:  start,
		done:   make(chan struct{}),
	}, nil
}

func (p *sandboxProc) startAppContainerStream(inv *preparedInvocation) (*sandboxProcess, error) {
	launchBin, launchArgs, sid, capSID, err := p.s.native.win.prepareCommand(
		p.s,
		inv.resolvedBin,
		inv.args,
		inv.readOnly,
	)
	if err != nil {
		return nil, err
	}

	pipes, err := createChildStdioPipes()
	if err != nil {
		return nil, err
	}

	start := time.Now()

	pi, err := launchAppContainerSuspended(launchBin, launchArgs, inv.targetDir, inv.envSlice, sid, capSID, pipes)
	pipes.closeChildEnds()

	if err != nil {
		pipes.closeParentEnds()
		return nil, err
	}

	if err := inv.tree.attachHandle(pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		pipes.closeParentEnds()

		return nil, err
	}

	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = inv.tree.killTree()
		_ = windows.CloseHandle(pi.Thread)
		inv.tree.clearProcHandle()
		_ = windows.CloseHandle(pi.Process)
		pipes.closeParentEnds()

		return nil, fmt.Errorf("sandbox: resume appcontainer thread: %w", err)
	}

	_ = windows.CloseHandle(pi.Thread)

	stdinFile := os.NewFile(uintptr(pipes.wStdin), "appcontainer-stdin")
	stdoutFile := os.NewFile(uintptr(pipes.rStdout), "appcontainer-stdout")
	stderrFile := os.NewFile(uintptr(pipes.rStderr), "appcontainer-stderr")

	runner := &winAppContainerRunner{
		tree:        inv.tree,
		procHandle:  pi.Process,
		closeOnWait: []io.Closer{stdinFile, stdoutFile, stderrFile},
	}

	return &sandboxProcess{
		p:      p,
		runner: runner,
		tree:   inv.tree,
		pid:    int(pi.ProcessId),
		start:  start,
		stdin:  stdinFile,
		stdout: stdoutFile,
		stderr: stderrFile,
		done:   make(chan struct{}),
	}, nil
}

type childStdioPipes struct {
	rStdin  windows.Handle
	wStdin  windows.Handle
	rStdout windows.Handle
	wStdout windows.Handle
	rStderr windows.Handle
	wStderr windows.Handle
}

func createChildStdioPipes() (*childStdioPipes, error) {
	var p childStdioPipes

	if err := windows.CreatePipe(&p.rStdin, &p.wStdin, nil, 0); err != nil {
		return nil, fmt.Errorf("sandbox: create stdin pipe: %w", err)
	}

	err := windows.SetHandleInformation(p.rStdin, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	if err != nil {
		p.closeAll()
		return nil, fmt.Errorf("sandbox: mark stdin inheritable: %w", err)
	}

	if err := windows.CreatePipe(&p.rStdout, &p.wStdout, nil, 0); err != nil {
		p.closeAll()
		return nil, fmt.Errorf("sandbox: create stdout pipe: %w", err)
	}

	err = windows.SetHandleInformation(p.wStdout, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	if err != nil {
		p.closeAll()
		return nil, fmt.Errorf("sandbox: mark stdout inheritable: %w", err)
	}

	if err := windows.CreatePipe(&p.rStderr, &p.wStderr, nil, 0); err != nil {
		p.closeAll()
		return nil, fmt.Errorf("sandbox: create stderr pipe: %w", err)
	}

	err = windows.SetHandleInformation(p.wStderr, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	if err != nil {
		p.closeAll()
		return nil, fmt.Errorf("sandbox: mark stderr inheritable: %w", err)
	}

	return &p, nil
}

func (p *childStdioPipes) closeChildEnds() {
	closeValidHandle(&p.rStdin)
	closeValidHandle(&p.wStdout)
	closeValidHandle(&p.wStderr)
}

func (p *childStdioPipes) closeParentEnds() {
	closeValidHandle(&p.wStdin)
	closeValidHandle(&p.rStdout)
	closeValidHandle(&p.rStderr)
}

func (p *childStdioPipes) closeAll() {
	p.closeChildEnds()
	p.closeParentEnds()
}

func closeValidHandle(h *windows.Handle) {
	if *h != 0 && *h != windows.InvalidHandle {
		_ = windows.CloseHandle(*h)
		*h = 0
	}
}

func launchAppContainerSuspended(
	bin string,
	args []string,
	workDir string,
	envSlice []string,
	sid *windows.SID,
	capSID *windows.SID,
	pipes *childStdioPipes,
) (windows.ProcessInformation, error) {
	var pi windows.ProcessInformation

	appName, err := windows.UTF16PtrFromString(bin)
	if err != nil {
		return pi, fmt.Errorf("sandbox: encode executable %q: %w", bin, err)
	}

	cmdLineStr := windows.ComposeCommandLine(append([]string{bin}, args...))

	cmdLine, err := windows.UTF16PtrFromString(cmdLineStr)
	if err != nil {
		return pi, fmt.Errorf("sandbox: encode command line: %w", err)
	}

	curDir, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return pi, fmt.Errorf("sandbox: encode working directory %q: %w", workDir, err)
	}

	envBlock, err := createWindowsEnvBlock(envSlice)
	if err != nil {
		return pi, err
	}

	attrList, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return pi, fmt.Errorf("sandbox: allocate proc thread attributes: %w", err)
	}

	defer attrList.Delete()

	var pinner runtime.Pinner
	defer pinner.Unpin()

	pinner.Pin(sid)

	secCaps := winSecurityCapabilities{
		AppContainerSid: sid,
	}

	var capAttr windows.SIDAndAttributes

	if capSID != nil {
		pinner.Pin(capSID)

		capAttr = windows.SIDAndAttributes{
			Sid:        capSID,
			Attributes: windows.SE_GROUP_ENABLED,
		}
		pinner.Pin(&capAttr)
		secCaps.Capabilities = &capAttr
		secCaps.CapabilityCount = 1
	}

	pinner.Pin(&secCaps)

	if err := attrList.Update(
		procThreadAttributeSecurityCapabilities,
		unsafe.Pointer(&secCaps),
		unsafe.Sizeof(secCaps),
	); err != nil {
		return pi, fmt.Errorf("sandbox: set security capabilities attribute: %w", err)
	}

	handleList := [3]windows.Handle{pipes.rStdin, pipes.wStdout, pipes.wStderr}
	pinner.Pin(&handleList[0])

	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handleList[0]),
		uintptr(len(handleList))*unsafe.Sizeof(handleList[0]),
	); err != nil {
		return pi, fmt.Errorf("sandbox: set handle list attribute: %w", err)
	}

	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput = pipes.rStdin
	si.StdOutput = pipes.wStdout
	si.StdErr = pipes.wStderr
	si.ProcThreadAttributeList = attrList.List()

	flags := uint32(
		windows.EXTENDED_STARTUPINFO_PRESENT |
			windows.CREATE_NEW_PROCESS_GROUP |
			windows.CREATE_NO_WINDOW |
			windows.CREATE_SUSPENDED |
			windows.CREATE_UNICODE_ENVIRONMENT,
	)

	err = windows.CreateProcess(
		appName,
		cmdLine,
		nil,
		nil,
		true,
		flags,
		envBlock,
		curDir,
		&si.StartupInfo,
		&pi,
	)
	if err != nil {
		return pi, fmt.Errorf("sandbox: CreateProcessW %q in AppContainer: %w", bin, err)
	}

	return pi, nil
}

func createWindowsEnvBlock(env []string) (*uint16, error) {
	if len(env) == 0 {
		empty := []uint16{0, 0}
		return &empty[0], nil
	}

	var block []uint16

	for _, entry := range env {
		if strings.ContainsRune(entry, 0) {
			return nil, errors.New("sandbox: environment entry contains NUL byte")
		}

		u, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, fmt.Errorf("sandbox: encode environment entry: %w", err)
		}

		block = append(block, u...)
	}

	block = append(block, 0)

	return &block[0], nil
}

type winAppContainerRunner struct {
	tree        *procTree
	procHandle  windows.Handle
	ioWG        *sync.WaitGroup
	closeOnWait []io.Closer
}

func (r *winAppContainerRunner) wait() (int, error) {
	var waitErr error

	event, err := windows.WaitForSingleObject(r.procHandle, windows.INFINITE)
	if err != nil {
		waitErr = fmt.Errorf("sandbox: wait for appcontainer process: %w", err)
	} else if event == windows.WAIT_FAILED {
		waitErr = errors.New("sandbox: wait for appcontainer process failed")
	}

	var code uint32
	if waitErr == nil {
		if gerr := windows.GetExitCodeProcess(r.procHandle, &code); gerr != nil {
			waitErr = fmt.Errorf("sandbox: query appcontainer exit code: %w", gerr)
		}
	}

	r.tree.clearProcHandle()
	_ = windows.CloseHandle(r.procHandle)
	r.procHandle = 0

	if r.ioWG != nil {
		r.ioWG.Wait()
	}

	for _, c := range r.closeOnWait {
		_ = c.Close()
	}

	if waitErr != nil {
		return -1, waitErr
	}

	return int(code), nil
}

type syncWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.w.Write(p)
}

func wrapSharedWriters(stdout, stderr io.Writer) (io.Writer, io.Writer) {
	if stdout == nil || stderr == nil || !isSameWriter(stdout, stderr) {
		return stdout, stderr
	}

	var mu sync.Mutex

	return &syncWriter{mu: &mu, w: stdout}, &syncWriter{mu: &mu, w: stderr}
}

func isSameWriter(a, b io.Writer) bool {
	ta := reflect.TypeOf(a)
	tb := reflect.TypeOf(b)

	if ta == nil || tb == nil || ta != tb || !ta.Comparable() {
		return false
	}

	return a == b
}

type procTree struct {
	mu         sync.Mutex
	job        windows.Handle
	proc       *os.Process
	procHandle windows.Handle
	closed     bool
	attached   bool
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

func (t *procTree) attachHandle(procHandle windows.Handle) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.job == 0 {
		return errors.New("sandbox: job object is closed")
	}

	if err := windows.AssignProcessToJobObject(t.job, procHandle); err != nil {
		return fmt.Errorf("sandbox: assign appcontainer process to job object: %w", err)
	}

	t.procHandle = procHandle
	t.attached = true

	return nil
}

func (t *procTree) clearProcHandle() {
	t.mu.Lock()
	t.procHandle = 0
	t.mu.Unlock()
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

	if closed {
		return os.ErrProcessDone
	}

	if proc == nil {
		return syscall.EWINDOWS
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

	if t.procHandle != 0 {
		if err := windows.TerminateProcess(t.procHandle, 1); err == nil {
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
	t.procHandle = 0

	if t.job != 0 {
		err := windows.CloseHandle(t.job)
		t.job = 0

		return err
	}

	return nil
}
