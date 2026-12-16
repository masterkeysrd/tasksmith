package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/shell"
)

const defaultSafePath = shell.DefaultUnixSafePath

// sandboxProc implements the Proc capability.
type sandboxProc struct {
	s      *session
	mu     sync.Mutex
	active map[int]*sandboxProcess
}

func newSandboxProc(s *session) *sandboxProc {
	return &sandboxProc{
		s:      s,
		active: make(map[int]*sandboxProcess),
	}
}

func (p *sandboxProc) resolveWorkDir(dir string) (string, error) {
	rel, err := p.s.fsCap.resolvePath(dir)
	if err != nil {
		return "", err
	}

	target := filepath.Join(p.s.workDir, rel)

	info, err := p.s.root.Stat(rel)
	if err != nil {
		return "", wrapRootError(err)
	}

	if !info.IsDir() {
		return "", fmt.Errorf("%w: working directory %q is not a directory", ErrInvalidConfig, dir)
	}

	return target, nil
}

// buildEnv constructs a deterministic environment slice strictly from
// Config.Env and Command.Env without ever inspecting os.Environ() or os.Getenv().
// An unsandboxed command runs directly on the host, so it keeps host HOME and
// temp/cache semantics like ModeLocal instead of the confined sandbox temp dir.
func (p *sandboxProc) buildEnv(cmdEnv map[string]string, workDir string, unsandboxed bool) ([]string, string, string) {
	isWin := runtime.GOOS == "windows"
	merged := make(map[string]string, len(p.s.cfg.Env)+len(cmdEnv)+10)
	keyOrder := make(map[string]string, len(p.s.cfg.Env)+len(cmdEnv)+10)

	setEnv := func(k, v string) {
		if !isWin {
			merged[k] = v
			return
		}

		lower := strings.ToLower(k)
		if prev, exists := keyOrder[lower]; exists && prev != k {
			delete(merged, prev)
		}

		keyOrder[lower] = k
		merged[k] = v
	}

	getEnv := func(k string) (string, bool) {
		if !isWin {
			v, ok := merged[k]
			return v, ok
		}

		lower := strings.ToLower(k)
		if realKey, ok := keyOrder[lower]; ok {
			return merged[realKey], true
		}

		return "", false
	}

	for k, v := range p.s.cfg.Env {
		setEnv(k, v)
	}

	for k, v := range cmdEnv {
		setEnv(k, v)
	}

	if _, ok := getEnv("PATH"); !ok {
		if isWin {
			setEnv("PATH", shell.DefaultWindowsSafePath(func(k string) string {
				v, _ := getEnv(k)
				return v
			}))
		} else {
			setEnv("PATH", defaultSafePath)
		}
	}

	if isWin {
		sysRoot, ok := getEnv("SystemRoot")
		if !ok || strings.TrimSpace(sysRoot) == "" {
			sysRoot = strings.TrimSpace(os.Getenv("SystemRoot"))
			if sysRoot == "" {
				sysRoot = `C:\Windows`
			}

			setEnv("SystemRoot", sysRoot)
		}

		if _, ok := getEnv("WINDIR"); !ok {
			setEnv("WINDIR", sysRoot)
		}

		progFiles, ok := getEnv("ProgramFiles")
		if !ok || strings.TrimSpace(progFiles) == "" {
			progFiles = strings.TrimSpace(os.Getenv("ProgramFiles"))
			if progFiles == "" {
				progFiles = `C:\Program Files`
			}

			setEnv("ProgramFiles", progFiles)
		}

		// Pin PSModulePath with System32\WindowsPowerShell\v1.0\Modules first so
		// Windows PowerShell 5.1 resolves built-in cmdlets (Get-Location,
		// Remove-Item, ...) immediately without falling back to the machine
		// registry PSModulePath (which on CI hosts can contain hundreds of
		// third-party modules like Azure/SQL Server before System32) or
		// prepending ProgramFiles\WindowsPowerShell\Modules ahead of System32.
		if _, ok := getEnv("PSModulePath"); !ok {
			setEnv("PSModulePath", strings.Join([]string{
				filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "Modules"),
				filepath.Join(progFiles, "WindowsPowerShell", "Modules"),
			}, ";"))
		}
	}

	if _, ok := getEnv("HOME"); !ok {
		if p.s.mode == ModeNative && p.s.tempDir != "" && !unsandboxed {
			setEnv("HOME", filepath.Join(p.s.tempDir, "home"))
		} else {
			home, err := os.UserHomeDir()
			if err != nil || strings.TrimSpace(home) == "" {
				home = os.TempDir()
			}

			setEnv("HOME", home)
		}
	}

	if _, ok := getEnv("PWD"); !ok {
		setEnv("PWD", workDir)
	}

	if p.s.mode == ModeNative && p.s.tempDir != "" && !unsandboxed {
		// The kernel profile only allows writes inside WorkDir and the sandbox
		// temp dir, so a host TMPDIR/TEMP/TMP inherited from the base environment
		// would point at a directory child processes cannot write to. Always redirect.
		sbxTmp := filepath.Join(p.s.tempDir, "tmp")
		setEnv("TMPDIR", sbxTmp)

		if isWin {
			setEnv("TEMP", sbxTmp)
			setEnv("TMP", sbxTmp)

			if _, ok := getEnv("USERPROFILE"); !ok {
				setEnv("USERPROFILE", filepath.Join(p.s.tempDir, "home"))
			}

			if _, ok := getEnv("LOCALAPPDATA"); !ok {
				setEnv("LOCALAPPDATA", filepath.Join(p.s.tempDir, "appdata", "local"))
			}
		}

		if _, ok := getEnv("XDG_CACHE_HOME"); !ok {
			setEnv("XDG_CACHE_HOME", filepath.Join(p.s.tempDir, "cache"))
		}

		if _, ok := getEnv("GOCACHE"); !ok {
			setEnv("GOCACHE", filepath.Join(p.s.tempDir, "gocache"))
		}
	} else if _, ok := getEnv("TMPDIR"); !ok {
		setEnv("TMPDIR", os.TempDir())
	}

	if p.s.mode == ModeNative && !unsandboxed && !isWin {
		// Under the network allowlist posture the kernel profile only lets
		// children reach the daemon-side domain proxy, so every proxy-aware
		// tool must be pointed at it. NO_PROXY stays empty: nothing may
		// bypass the proxy, and the proxy itself can still reach explicitly
		// allowed loopback targets. On Windows, RelayRunWindows binds the
		// intra-AppContainer loopback port and injects these variables.
		if addr := p.s.netProxyAddrLocked(); addr != "" {
			proxyURL := "http://" + addr
			setEnv("HTTP_PROXY", proxyURL)
			setEnv("HTTPS_PROXY", proxyURL)
			setEnv("ALL_PROXY", proxyURL)
			setEnv("NO_PROXY", "")
			setEnv("http_proxy", proxyURL)
			setEnv("https_proxy", proxyURL)
			setEnv("all_proxy", proxyURL)
			setEnv("no_proxy", "")
		}
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}

	if isWin {
		sort.Slice(keys, func(i, j int) bool {
			return strings.ToLower(keys[i]) < strings.ToLower(keys[j])
		})
	} else {
		sort.Strings(keys)
	}

	envSlice := make([]string, 0, len(keys))
	for _, k := range keys {
		envSlice = append(envSlice, k+"="+merged[k])
	}

	pathVal, _ := getEnv("PATH")
	pathExtVal, _ := getEnv("PATHEXT")

	return envSlice, pathVal, pathExtVal
}

// resolveExecutable locates cmdName using the sandbox's explicit PATH variable
// rather than exec.LookPath (which reads the host daemon's os.Getenv("PATH")).
func resolveExecutable(cmdName, pathEnv, pathExt, workDir string) (string, error) {
	name := strings.TrimSpace(cmdName)
	if name == "" {
		return "", fmt.Errorf("%w: command name is required", ErrInvalidConfig)
	}

	if runtime.GOOS == "windows" {
		return resolveWindowsExecutable(name, pathEnv, pathExt, workDir)
	}

	if strings.ContainsRune(name, filepath.Separator) {
		if filepath.IsAbs(name) {
			return filepath.Clean(name), nil
		}

		clean := filepath.Clean(name)
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: relative command path %q escapes working directory", ErrPathEscape, cmdName)
		}

		return filepath.Join(workDir, clean), nil
	}

	for dir := range strings.SplitSeq(pathEnv, string(filepath.ListSeparator)) {
		if dir == "" {
			continue
		}

		candidate := filepath.Join(dir, name)

		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}

	return "", fmt.Errorf("sandbox: executable %q not found in sandbox PATH", name)
}

func resolveWindowsExecutable(name, pathEnv, pathExt, workDir string) (string, error) {
	hasSep := strings.ContainsAny(name, `/\`) || filepath.VolumeName(name) != ""
	if hasSep {
		if filepath.IsAbs(name) {
			return filepath.Clean(name), nil
		}

		clean := filepath.Clean(name)
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: relative command path %q escapes working directory", ErrPathEscape, name)
		}

		return filepath.Join(workDir, clean), nil
	}

	if found, ok := shell.LookPath(name, pathEnv, pathExt, "windows", os.Stat); ok {
		return found, nil
	}

	return "", fmt.Errorf("sandbox: executable %q not found in sandbox PATH", name)
}

type preparedInvocation struct {
	targetDir   string
	resolvedBin string
	args        []string
	envSlice    []string
	readOnly    bool
	unsandboxed bool
	tree        *procTree
}

type childRunner interface {
	wait() (int, error)
}

type cmdChildRunner struct {
	cmd *exec.Cmd
}

func (r *cmdChildRunner) wait() (int, error) {
	waitErr := r.cmd.Wait()
	if waitErr == nil {
		return 0, nil
	}

	if exitErr, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		return exitErr.ExitCode(), nil
	}

	return -1, waitErr
}

func (p *sandboxProc) prepareInvocation(cmd Command) (*preparedInvocation, error) {
	if p.s.isClosed() {
		return nil, ErrSandboxClosed
	}

	if cmd.Unsandboxed && (cmd.ReadOnly || p.s.readOnly.Load()) {
		return nil, fmt.Errorf(
			"%w: unsandboxed execution is not allowed when the command or session is read-only",
			ErrReadOnly,
		)
	}

	targetDir, err := p.resolveWorkDir(cmd.Dir)
	if err != nil {
		return nil, err
	}

	p.s.envMu.Lock()
	defer p.s.envMu.Unlock()

	if p.s.mode == ModeNative && !cmd.Unsandboxed {
		if err := p.s.ensureTempDirLocked(); err != nil {
			return nil, err
		}

		if err := p.s.ensureNetProxyLocked(); err != nil {
			return nil, err
		}
	}

	envSlice, pathEnv, pathExt := p.buildEnv(cmd.Env, targetDir, cmd.Unsandboxed)

	resolvedBin, err := resolveExecutable(cmd.Name, pathEnv, pathExt, targetDir)
	if err != nil {
		return nil, err
	}

	tree, err := newProcTree()
	if err != nil {
		return nil, err
	}

	return &preparedInvocation{
		targetDir:   targetDir,
		resolvedBin: resolvedBin,
		args:        append([]string(nil), cmd.Args...),
		envSlice:    envSlice,
		readOnly:    cmd.ReadOnly,
		unsandboxed: cmd.Unsandboxed,
		tree:        tree,
	}, nil
}

func (p *sandboxProc) Exec(ctx context.Context, cmd Command) (*ExecResult, error) {
	if p.s.isClosed() {
		return nil, ErrSandboxClosed
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	timeout := cmd.Timeout
	if timeout <= 0 {
		timeout = p.s.cfg.DefaultTimeout
	}

	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var stdoutBuf, stderrBuf bytes.Buffer

	procHandle, err := p.startExec(cmd, &stdoutBuf, &stderrBuf)
	if err != nil {
		return nil, err
	}

	pid := procHandle.pid

	// Watch context cancellation while process runs.
	watchDone := make(chan struct{})

	go func() {
		select {
		case <-ctx.Done():
			_ = procHandle.Kill()
		case <-watchDone:
		}
	}()

	exitCode, waitErr := procHandle.runner.wait()

	close(watchDone)
	close(procHandle.done)

	// Reap any leftover child processes in the process group / job.
	_ = procHandle.tree.killTree()
	_ = procHandle.tree.close()
	p.unregister(pid)

	duration := time.Since(procHandle.start)

	var resStdout, resStderr []byte
	if cmd.Stdout == nil {
		resStdout = stdoutBuf.Bytes()
	}

	if cmd.Stderr == nil {
		resStderr = stderrBuf.Bytes()
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return &ExecResult{
			Stdout:   resStdout,
			Stderr:   resStderr,
			ExitCode: exitCode,
			Duration: duration,
		}, ctxErr
	}

	if waitErr != nil {
		return nil, waitErr
	}

	return &ExecResult{
		Stdout:   resStdout,
		Stderr:   resStderr,
		ExitCode: exitCode,
		Duration: duration,
	}, nil
}

func (p *sandboxProc) startExec(cmd Command, stdoutBuf, stderrBuf *bytes.Buffer) (*sandboxProcess, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	inv, err := p.prepareInvocation(cmd)
	if err != nil {
		return nil, err
	}

	stdoutDst := io.Writer(stdoutBuf)
	if cmd.Stdout != nil {
		stdoutDst = cmd.Stdout
	}

	stderrDst := io.Writer(stderrBuf)
	if cmd.Stderr != nil {
		stderrDst = cmd.Stderr
	}

	procHandle, err := p.startPreparedExec(inv, cmd.Stdin, stdoutDst, stderrDst)
	if err != nil {
		_ = inv.tree.close()
		return nil, err
	}

	p.active[procHandle.pid] = procHandle

	return procHandle, nil
}

func (p *sandboxProc) Start(ctx context.Context, cmd Command) (Process, error) {
	if p.s.isClosed() {
		return nil, ErrSandboxClosed
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	inv, err := p.prepareInvocation(cmd)
	if err != nil {
		return nil, err
	}

	procHandle, err := p.startPreparedStream(inv)
	if err != nil {
		_ = inv.tree.close()
		return nil, err
	}

	p.active[procHandle.pid] = procHandle

	go func() {
		select {
		case <-ctx.Done():
			_ = procHandle.Kill()
		case <-procHandle.done:
		}
	}()

	return procHandle, nil
}

func (p *sandboxProc) startStdExecCmd(
	bin string,
	args []string,
	inv *preparedInvocation,
	stdin io.Reader,
	stdout, stderr io.Writer,
) (*sandboxProcess, error) {
	execCmd := exec.Command(bin, args...)
	execCmd.Dir = inv.targetDir
	execCmd.Env = inv.envSlice
	execCmd.Stdout = stdout
	execCmd.Stderr = stderr

	if stdin != nil {
		execCmd.Stdin = stdin
	}

	inv.tree.prepareCmd(execCmd)

	start := time.Now()

	if err := execCmd.Start(); err != nil {
		return nil, err
	}

	if err := inv.tree.attach(execCmd.Process); err != nil {
		_ = execCmd.Process.Kill()
		_ = execCmd.Wait()

		return nil, err
	}

	return &sandboxProcess{
		p:      p,
		runner: &cmdChildRunner{cmd: execCmd},
		tree:   inv.tree,
		pid:    execCmd.Process.Pid,
		start:  start,
		done:   make(chan struct{}),
	}, nil
}

func (p *sandboxProc) startStdStreamCmd(
	bin string,
	args []string,
	inv *preparedInvocation,
) (*sandboxProcess, error) {
	execCmd := exec.Command(bin, args...)
	execCmd.Dir = inv.targetDir
	execCmd.Env = inv.envSlice
	inv.tree.prepareCmd(execCmd)

	stdinPipe, err := execCmd.StdinPipe()
	if err != nil {
		return nil, err
	}

	stdoutPipe, err := execCmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, err
	}

	stderrPipe, err := execCmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()

		return nil, err
	}

	start := time.Now()

	if err := execCmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()

		return nil, err
	}

	if err := inv.tree.attach(execCmd.Process); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		_ = execCmd.Process.Kill()
		_ = execCmd.Wait()

		return nil, err
	}

	return &sandboxProcess{
		p:      p,
		runner: &cmdChildRunner{cmd: execCmd},
		tree:   inv.tree,
		pid:    execCmd.Process.Pid,
		start:  start,
		stdin:  stdinPipe,
		stdout: stdoutPipe,
		stderr: stderrPipe,
		done:   make(chan struct{}),
	}, nil
}

func (p *sandboxProc) unregister(pid int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, pid)
}

func (p *sandboxProc) closeAll() error {
	p.mu.Lock()

	procs := make([]*sandboxProcess, 0, len(p.active))
	for _, proc := range p.active {
		procs = append(procs, proc)
	}

	p.mu.Unlock()

	var errs []error

	for _, proc := range procs {
		if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// sandboxProcess implements the Process interface.
type sandboxProcess struct {
	p        *sandboxProc
	runner   childRunner
	tree     *procTree
	pid      int
	start    time.Time
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	stderr   io.ReadCloser
	done     chan struct{}
	waitOnce sync.Once
	res      *ExecResult
	waitErr  error
}

func (sp *sandboxProcess) PID() int {
	return sp.pid
}

func (sp *sandboxProcess) Stdin() io.WriteCloser {
	return sp.stdin
}

func (sp *sandboxProcess) Stdout() io.ReadCloser {
	return sp.stdout
}

func (sp *sandboxProcess) Stderr() io.ReadCloser {
	return sp.stderr
}

func (sp *sandboxProcess) Wait() (*ExecResult, error) {
	sp.waitOnce.Do(func() {
		exitCode, waitErr := sp.runner.wait()
		close(sp.done)

		_ = sp.tree.killTree()
		_ = sp.tree.close()
		sp.p.unregister(sp.pid)

		duration := time.Since(sp.start)
		if waitErr != nil {
			sp.waitErr = waitErr
			return
		}

		sp.res = &ExecResult{
			ExitCode: exitCode,
			Duration: duration,
		}
	})

	return sp.res, sp.waitErr
}

func (sp *sandboxProcess) Signal(sig os.Signal) error {
	return sp.tree.signal(sig)
}

func (sp *sandboxProcess) Kill() error {
	return sp.tree.killTree()
}
