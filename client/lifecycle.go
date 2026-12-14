package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/version"
)

// Daemon process lifecycle helpers. They live beside the client so Go
// consumers (CI scripts, custom harnesses, external SDK shells) drive the
// whole connect-or-spawn flow through this one public package, matching the
// behavior of the `tasksmith` CLI itself.

// DefaultSocketPath returns the default XDG runtime Unix domain socket path
// ("brain.sock") the daemon serves.
func DefaultSocketPath() (string, error) {
	return xdg.DefaultSocketPath()
}

// DefaultLockPath returns the default XDG runtime lockfile path ("brain.lock")
// paired with [DefaultSocketPath].
func DefaultLockPath() (string, error) {
	return xdg.DefaultLockPath()
}

// LockPathForSocket returns the lockfile path paired with a socket path: the
// same directory and base name with a ".lock" extension. A socket that does
// not end in ".sock" gets ".lock" appended.
func LockPathForSocket(socketPath string) string {
	return xdg.LockPathForSocket(socketPath)
}

// SpawnedDaemon describes a detached daemon child process spawned by
// [SpawnDetached]. The process is reaped asynchronously; Done closes when the
// child exits for any reason, letting callers waiting on the socket notice an
// early startup failure immediately instead of polling until their deadline.
type SpawnedDaemon struct {
	PID  int
	Done <-chan struct{}
}

// SpawnDetached resolves the current executable and spawns a background detached daemon process.
// If spawnArgs is empty, default arguments ["daemon", "serve", "--socket", <socketPath>] are used.
// The child process is detached with Setsid and reaped asynchronously in a goroutine.
func SpawnDetached(socketPath string, spawnArgs ...string) (*SpawnedDaemon, error) {
	return SpawnDetachedWithLog(socketPath, "", spawnArgs...)
}

// SpawnDetachedWithLog behaves like [SpawnDetached] and additionally redirects the
// child's stderr to stderrPath when provided, so startup failures of a detached
// daemon are recoverable instead of silently discarded. If stderrPath is empty, a
// best-effort path inside the XDG logs directory is used; stderr is discarded when
// the log directory cannot be resolved.
func SpawnDetachedWithLog(socketPath, stderrPath string, spawnArgs ...string) (*SpawnedDaemon, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable path: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return nil, fmt.Errorf("create socket directory: %w", err)
	}

	args := spawnArgs
	if len(args) == 0 {
		if !isTaskSmithCLIExecutable(exe) {
			exe, err = exec.LookPath("tasksmith")
			if err != nil {
				return nil, fmt.Errorf("locate tasksmith daemon executable: %w", err)
			}
		}
		args = []string{"daemon", "serve", "--socket", socketPath}
	}

	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil

	cmd.Stdout = nil
	if f := openSpawnLog(stderrPath); f != nil {
		cmd.Stderr = f
		defer func() {
			_ = f.Close()
		}()
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spawn background daemon: %w", err)
	}

	done := make(chan struct{})

	pid := cmd.Process.Pid
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	return &SpawnedDaemon{PID: pid, Done: done}, nil
}

func isTaskSmithCLIExecutable(exe string) bool {
	if info, ok := debug.ReadBuildInfo(); ok && info.Path != "" {
		return info.Path == "github.com/masterkeysrd/tasksmith/cmd/tasksmith"
	}

	return filepath.Base(exe) == "tasksmith"
}

// spawnLogMaxBytes bounds daemon-spawn.log; when a new spawn finds the file
// larger, the previous contents move to a single ".1" backup so a repeatedly
// failing daemon cannot grow the log without limit.
const spawnLogMaxBytes = 256 * 1024

// openSpawnLog opens (creating parents) the file a detached daemon's stderr is
// written to, rotating an oversized previous log to "<name>.1" first. It falls
// back to "<logs>/daemon-spawn.log" and returns nil when no writable location
// can be resolved.
func openSpawnLog(stderrPath string) *os.File {
	path := stderrPath
	if path == "" {
		logsDir, err := xdg.LogsDir()
		if err != nil {
			return nil
		}
		path = filepath.Join(logsDir, "daemon-spawn.log")
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil
	}
	rotateSpawnLog(path)

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}

	return f
}

// rotateSpawnLog moves an oversized spawn log to a single ".1" backup.
func rotateSpawnLog(path string) {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() < spawnLogMaxBytes {
		return
	}
	_ = os.Rename(path, path+".1")
}

// SpawnLogHint returns the daemon log directory for user-facing error messages,
// falling back to the documented default when it cannot be resolved.
func SpawnLogHint() string {
	logsDir, err := xdg.LogsDir()
	if err != nil {
		return "~/.local/state/tasksmith/logs"
	}

	return logsDir
}

// SpawnWaitTimeout bounds how long [ConnectOrStart] waits for a freshly
// spawned daemon to become healthy. It is a var so tests can shorten the bound.
var SpawnWaitTimeout = 15 * time.Second

// socketHealthInterval paces health probes while waiting for a spawned daemon.
const socketHealthInterval = 40 * time.Millisecond

// WaitForSocketHealthy polls a health probe against a freshly spawned daemon
// until it answers, the spawned child exits (surfacing the failure immediately
// with a pointer to the daemon logs), or timeout elapses. health is injected so
// callers own their client plumbing without this package depending on the HTTP
// client; it returns the daemon's health payload when the probe succeeds
// (may be nil for callers that only track liveness).
func WaitForSocketHealthy(
	ctx context.Context,
	socketPath string,
	spawned *SpawnedDaemon,
	timeout time.Duration,
	health func(context.Context) (*api.HealthResponse, error),
) (*api.HealthResponse, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(socketHealthInterval)
	defer ticker.Stop()

	var exited <-chan struct{}
	if spawned != nil {
		exited = spawned.Done
	}

	for {
		select {
		case <-waitCtx.Done():
			return nil, fmt.Errorf(
				"timed out waiting for daemon at %q: %w (see logs in %s)",
				socketPath,
				waitCtx.Err(),
				SpawnLogHint(),
			)
		case <-exited:
			return nil, fmt.Errorf(
				"daemon process (pid=%d) exited before becoming healthy (see logs in %s)",
				spawned.PID,
				SpawnLogHint(),
			)
		case <-ticker.C:
			h, err := health(waitCtx)
			if err == nil {
				return h, nil
			}
		}
	}
}

// socketLockReleaseTimeout bounds how long callers wait for a stopping daemon to
// release its lock. Teardown (workspaces, MCP children, database) happens after
// the socket is already closed, so health failing alone does not mean a respawn
// can acquire the lock.
const socketLockReleaseTimeout = 10 * time.Second

// WaitForSocketLockRelease blocks until the lock paired with socketPath is free
// (the previous daemon finished teardown). It returns nil immediately when no
// lock file exists, and a timeout error when the holder never releases; the
// spawned daemon's own retry window may still recover such a handoff.
func WaitForSocketLockRelease(ctx context.Context, socketPath string) error {
	return waitForSocketLockRelease(ctx, socketPath, nil, nil)
}

func probeSocketLock(ctx context.Context, lockPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if _, err := os.Stat(lockPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return sys.WaitForLockRelease(ctx, lockPath, 0, 0)
}

func waitForSocketLockRelease(ctx context.Context, socketPath string, status func(string), starter *Client) error {
	lock := LockPathForSocket(socketPath)
	if err := probeSocketLock(ctx, lock); !errors.Is(err, sys.ErrLocked) {
		return err
	}

	holder := "previous daemon"
	if pid, ok := sys.LockHolderPID(lock); ok {
		holder += fmt.Sprintf(" (pid %d)", pid)
	}

	emitStatus(status, "Waiting for "+holder+" to finish shutting down...")

	waitCtx, cancel := context.WithTimeout(ctx, socketLockReleaseTimeout)
	defer cancel()

	nextUpdate := time.Now().Add(2 * time.Second)
	for {
		err := sys.WaitForLockRelease(waitCtx, lock, 200*time.Millisecond, 50*time.Millisecond)
		if err == nil || (starter != nil && IsDaemonHealthy(waitCtx, starter)) {
			return nil
		}

		if !errors.Is(err, sys.ErrLocked) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}

			if errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("timed out waiting for previous daemon to release %q: %w; %s",
					lock, err, sys.LockRecoveryHint(lock))
			}

			return err
		}

		if !time.Now().Before(nextUpdate) {
			emitStatus(status, "Still waiting for "+holder+" to release lock...")
			nextUpdate = time.Now().Add(2 * time.Second)
		}
	}
}

// healthProbeTimeout bounds a single liveness ping during connect-or-start.
const healthProbeTimeout = 300 * time.Millisecond

// ConnectOrStart connects to an existing Brain Daemon at socketPath, or spawns
// a detached background daemon process (`os.Executable() daemon serve --socket <socketPath>`)
// and polls `/v1/health` until ready. An empty socketPath selects
// [DefaultSocketPath].
//
// When the running daemon was built from a different version than this client,
// ConnectOrStart restarts it only once every session is confirmed idle. In any
// other case — an active session or an unknown session state — the existing
// daemon is kept and the skew is returned as a user-facing notice so callers
// can surface it in their own UI; the user then restarts the daemon when it is
// safe instead of having work interrupted.
func ConnectOrStart(ctx context.Context, socketPath string, spawnArgs ...string) (*Client, []string, error) {
	return ConnectOrStartWithOptions(ctx, socketPath, ConnectOptions{SpawnArgs: spawnArgs})
}

// ConnectOptions configures [ConnectOrStartWithOptions].
type ConnectOptions struct {
	// SpawnArgs are extra arguments appended when spawning a detached daemon.
	SpawnArgs []string
	// OnStatus receives transient human-readable progress messages when startup
	// restarts an outdated daemon or waits for a previous daemon's lock handoff.
	OnStatus func(string)
}

func emitStatus(status func(string), msg string) {
	if status != nil {
		status(msg)
	}
}

// ConnectOrStartWithOptions behaves like [ConnectOrStart] with explicit
// [ConnectOptions], including optional transient startup status reporting.
func ConnectOrStartWithOptions(ctx context.Context, socketPath string, opts ConnectOptions) (*Client, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		defaultSock, err := DefaultSocketPath()
		if err != nil {
			return nil, nil, fmt.Errorf("resolve default socket path: %w", err)
		}
		socketPath = defaultSock
	}

	c, err := New(socketPath)
	if err != nil {
		return nil, nil, err
	}

	var notices []string

	h, healthy := healthDaemon(ctx, c)
	if healthy {
		if !DaemonVersionSkewed(h) {
			return c, notices, nil
		}

		for _, ws := range h.Workspaces {
			sessions, err := c.WithCWD(ws).ListSessions(ctx)
			if err == nil && !HasActiveSessions(sessions) {
				continue
			}
			notices = append(notices, fmt.Sprintf(
				"Daemon version %s differs from TaskSmith %s.\n"+
					"Restart the daemon when it is safe to update it: "+
					"run `tasksmith daemon stop` or press r in /daemon.",
				daemonVersionLabel(h),
				version.Get(),
			))

			return c, notices, nil
		}

		notices = append(notices, fmt.Sprintf(
			"Daemon version %s differs from TaskSmith %s; restarting the daemon to match.",
			daemonVersionLabel(h), version.Get()))
		emitStatus(opts.OnStatus, fmt.Sprintf("Daemon version %s differs from %s — restarting daemon...",
			daemonVersionLabel(h), version.Get()))

		if err := stopDaemon(ctx, c, opts.OnStatus); err != nil {
			return nil, notices, err
		}
	}

	message := "Starting Brain Daemon..."
	for attempt := 0; ; attempt++ {
		if err := waitForSocketLockRelease(ctx, socketPath, opts.OnStatus, c); err != nil {
			return nil, notices, err
		}

		if _, ok := healthDaemon(ctx, c); ok {
			return c, notices, nil
		}

		if err := ctx.Err(); err != nil {
			return nil, notices, err
		}

		emitStatus(opts.OnStatus, message)

		spawned, err := SpawnDetached(socketPath, opts.SpawnArgs...)
		if err != nil {
			return nil, notices, err
		}

		_, err = WaitForSocketHealthy(ctx, socketPath, spawned, SpawnWaitTimeout, c.Health)
		if err == nil {
			return c, notices, nil
		}

		select {
		case <-spawned.Done:
		default:
			return nil, notices, err
		}

		if _, ok := healthDaemon(ctx, c); ok {
			return c, notices, nil
		}

		if attempt != 0 || !errors.Is(probeSocketLock(ctx, LockPathForSocket(socketPath)), sys.ErrLocked) {
			return nil, notices, err
		}

		emitStatus(opts.OnStatus, "Previous daemon still shutting down — waiting and retrying...")
		message = "Retrying Brain Daemon start..."
	}
}

// DaemonVersionSkewed reports whether a healthy daemon's build version differs
// from this client's. Daemons that predate version reporting are treated as
// skewed so they get upgraded on the next client launch.
func DaemonVersionSkewed(h *api.HealthResponse) bool {
	if h == nil {
		return false
	}

	return strings.TrimSpace(h.Version) != version.Get()
}

// HasActiveSessions reports whether any session on the daemon is doing work
// that a restart would interrupt.
func HasActiveSessions(sessions []api.Session) bool {
	for _, s := range sessions {
		if s.Status != api.StatusIdle || len(s.Queue) != 0 || HasActiveSessions(s.Subagents) {
			return true
		}
	}

	return false
}

// daemonVersionLabel renders a health response version, tolerating daemons
// that predate version reporting.
func daemonVersionLabel(h *api.HealthResponse) string {
	if h == nil || strings.TrimSpace(h.Version) == "" {
		return "unknown"
	}

	return h.Version
}

func healthDaemon(ctx context.Context, c *Client) (*api.HealthResponse, bool) {
	pingCtx, cancel := context.WithTimeout(ctx, healthProbeTimeout)
	defer cancel()

	h, err := c.Health(pingCtx)
	if err != nil {
		return nil, false
	}

	return h, true
}

// StopDaemon asks a healthy daemon to shut down gracefully and waits for it
// to stop answering health checks *and* release brain.lock so a caller can
// safely spawn a replacement that acquires the lock on its first attempt.
func StopDaemon(ctx context.Context, c *Client) error {
	return stopDaemon(ctx, c, nil)
}

func stopDaemon(ctx context.Context, c *Client, status func(string)) error {
	shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := c.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("stop outdated daemon: %w", err)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()

	ticker := time.NewTicker(socketHealthInterval)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("timed out waiting for outdated daemon to exit: %w", waitCtx.Err())
		case <-ticker.C:
			if waitCtx.Err() != nil {
				return fmt.Errorf("timed out waiting for outdated daemon to exit: %w", waitCtx.Err())
			}

			if !IsDaemonHealthy(waitCtx, c) {
				return waitForSocketLockRelease(ctx, c.SocketPath(), status, nil)
			}
		}
	}
}

// IsDaemonHealthy reports whether the daemon answers a bounded health ping.
func IsDaemonHealthy(ctx context.Context, c *Client) bool {
	pingCtx, cancel := context.WithTimeout(ctx, healthProbeTimeout)
	defer cancel()
	_, err := c.Health(pingCtx)

	return err == nil
}
