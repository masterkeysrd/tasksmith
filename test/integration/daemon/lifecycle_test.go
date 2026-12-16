package daemon_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type wedgedPool struct{ gateway.Pool }

const wedgedMarker = "gateway pool Close started\n"

func (wedgedPool) Close() error {
	if _, err := fmt.Fprint(os.Stdout, wedgedMarker); err != nil {
		return err
	}

	select {}
}

func TestShutdownWatchdog(t *testing.T) {
	const key = "TASKSMITH_TEST_WEDGED_SOCKET"
	const expired = 42

	if socket := os.Getenv(key); socket != "" {
		d, err := daemon.New(daemon.Config{
			SocketPath:        socket,
			LockPath:          daemon.LockPathForSocket(socket),
			Logger:            log.Default(),
			GatewayPool:       wedgedPool{},
			OnShutdownTimeout: func() { os.Exit(expired) },
		})
		if err != nil {
			t.Fatal(err)
		}

		if err := d.Start(t.Context()); err != nil {
			t.Fatal(err)
		}

		t.Fatalf("wedged shutdown returned: %v", d.Close(t.Context()))
	}

	socket := testutil.ShortSocketPath(t, "brain.sock")

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestShutdownWatchdog$")
	cmd.Env = append(os.Environ(), key+"="+socket, "XDG_DATA_HOME="+filepath.Dir(socket))

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	marker, readErr := bufio.NewReader(stdout).ReadString('\n')
	lockPath := daemon.LockPathForSocket(socket)

	var lockErr error
	if readErr == nil && marker == wedgedMarker {
		lockErr = sys.WaitForLockRelease(ctx, lockPath, 0, 0)
	}

	err = cmd.Wait()
	if readErr != nil || marker != wedgedMarker {
		t.Fatalf(
			"child did not signal wedged shutdown: marker=%q read=%v exit=%v stderr=%s",
			marker, readErr, err, &stderr,
		)
	}

	if !errors.Is(lockErr, sys.ErrLocked) {
		t.Fatalf("lock probe during wedged shutdown = %v, want ErrLocked", lockErr)
	}

	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != expired {
		t.Fatalf("watchdog did not terminate the daemon: %v: %s", err, &stderr)
	}

	if err := sys.WaitForLockRelease(t.Context(), lockPath, 0, 0); err != nil {
		t.Fatalf("lock unavailable after watchdog: %v", err)
	}
}

func TestDaemonShutdownGoroutineLeaks(t *testing.T) {
	labels := pprof.Labels("daemon-cycle", t.Name())
	t.Run("cycle", func(t *testing.T) {
		pprof.Do(t.Context(), labels, func(ctx context.Context) {
			d := driver.New(t, testEnv).Daemon()
			if _, err := d.Client().Health(ctx); err != nil {
				t.Fatal(err)
			}

			if err := d.Raw().Close(ctx); err != nil {
				t.Fatal(err)
			}
		})
	})

	var leaks strings.Builder
	if err := pprof.Lookup("goroutineleak").WriteTo(&leaks, 1); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(leaks.String(), `"daemon-cycle":"`+t.Name()+`"`) {
		t.Fatalf("goroutines leaked by daemon cycle:\n%s", leaks.String())
	}
}

func TestDaemonCleanupDrainsNativeIndex(t *testing.T) {
	if err := sandbox.NativeAvailable(); err != nil {
		t.Skipf("native backend unavailable: %v", err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	d := driver.New(t, testEnv)

	ws, err := d.Workspaces().CreateTrusted(t, testutil.NewWorkspace(t))
	if err != nil {
		t.Fatal(err)
	}

	raw := d.Daemon().Raw()
	if _, err := raw.ListWorkspaceFiles(t.Context(), ws.Dir(), api.ListFilesRequest{}); err != nil {
		t.Fatal(err)
	}

	dirs, err := filepath.Glob(filepath.Join(tmp, "ts-sbx-*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("no native index temp directory: %v, %v", dirs, err)
	}

	if err := raw.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, dir := range dirs {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temp dir after shutdown: %s: %v", dir, err)
		}
	}
}

type waitingGatewayPool struct {
	gateway.Pool
	driverStarted <-chan struct{}
}

func (p waitingGatewayPool) Close() error {
	select {
	case <-p.driverStarted:
		return nil
	case <-time.After(time.Second):
		return errors.New("OAuth driver did not start closing alongside the gateway pool")
	}
}

type signalingDriver struct {
	auth.BrowserOAuthDriver
	started chan struct{}
}

func (d signalingDriver) Close() error {
	close(d.started)
	return nil
}

func TestDaemonCloseOverlapsSubsystemsAndReleasesLock(t *testing.T) {
	started := make(chan struct{})
	socket := testutil.ShortSocketPath(t, "brain.sock")
	lockPath := daemon.LockPathForSocket(socket)
	const budget = 2 * time.Second

	testutils.SetupXDG(t, "daemon-close")

	d, err := daemon.New(daemon.Config{
		SocketPath:       socket,
		LockPath:         lockPath,
		LockRetryTimeout: budget,
		Logger:           log.Default(),
		GatewayPool:      waitingGatewayPool{driverStarted: started},
		AuthConfig: auth.ManagerConfig{
			BrowserDrivers: map[string]auth.BrowserOAuthDriver{
				"test": signalingDriver{started: started},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(t.Context()) }()

	if err := d.Start(t.Context()); err != nil {
		t.Fatal(err)
	}

	start := time.Now()

	if err := d.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	lock, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("lock unavailable after shutdown: %v", err)
	}

	if err := sys.ReleaseLock(lock); err != nil {
		t.Fatal(err)
	}

	if elapsed := time.Since(start); elapsed >= budget {
		t.Fatalf("shutdown exceeded replacement daemon's handoff budget: %v", elapsed)
	}
}

func TestLockfileSingleInstanceProtection(t *testing.T) {
	testutils.SetupXDG(t, "lock-test")
	runDir := filepath.Dir(testutil.ShortSocketPath(t, "brain.sock"))
	sock1 := filepath.Join(runDir, "1.sock")
	sock2 := filepath.Join(runDir, "2.sock")
	lockPath := filepath.Join(runDir, "shared.lock")

	srv1, err := daemon.New(daemon.Config{
		SocketPath:  sock1,
		LockPath:    lockPath,
		GatewayPool: gateway.NewPool(),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("daemon.New srv1: %v", err)
	}

	if err := srv1.Start(context.Background()); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}
	defer func() {
		_ = srv1.Close(context.Background())
	}()

	srv2, err := daemon.New(daemon.Config{
		SocketPath:        sock2,
		LockRetryTimeout:  10 * time.Millisecond,
		LockRetryInterval: time.Millisecond,
		LockPath:          lockPath,
		GatewayPool:       gateway.NewPool(),
		Logger:            log.Default(),
	})
	if err != nil {
		t.Fatalf("daemon.New srv2: %v", err)
	}

	if err := srv2.Start(context.Background()); !errors.Is(err, daemon.ErrAlreadyRunning) {
		t.Fatalf("srv2.Start error = %v, want %v", err, daemon.ErrAlreadyRunning)
	}

	// After closing srv1, srv2 can acquire the lock and start cleanly.
	if err := srv1.Close(context.Background()); err != nil {
		t.Fatalf("srv1.Close: %v", err)
	}

	if err := srv2.Start(context.Background()); err != nil {
		t.Fatalf("srv2.Start after srv1 closed: %v", err)
	}
	_ = srv2.Close(context.Background())
}

type handoffPool struct {
	gateway.Pool
	closing chan struct{}
	release chan struct{}
}

func (p handoffPool) Close() error {
	close(p.closing)
	<-p.release

	return p.Pool.Close()
}

func TestStartRetriesLockDuringTeardown(t *testing.T) {
	testutils.SetupXDG(t, "lock-test")
	runDir := filepath.Dir(testutil.ShortSocketPath(t, "brain.sock"))
	sock := filepath.Join(runDir, "handoff.sock")
	lockPath := filepath.Join(runDir, "handoff.lock")

	pool := handoffPool{
		Pool:    gateway.NewPool(),
		closing: make(chan struct{}),
		release: make(chan struct{}),
	}

	old, err := daemon.New(daemon.Config{
		SocketPath:  sock,
		LockPath:    lockPath,
		GatewayPool: pool,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := old.Start(t.Context()); err != nil {
		t.Fatal(err)
	}

	srv, err := daemon.New(daemon.Config{
		SocketPath:        sock,
		LockRetryTimeout:  time.Second,
		LockRetryInterval: 5 * time.Millisecond,
		LockPath:          lockPath,
		GatewayPool:       gateway.NewPool(),
		Logger:            log.Default(),
	})
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}

	closed := make(chan error, 1)
	go func() { closed <- old.Close(t.Context()) }()
	<-pool.closing
	lockErr := sys.WaitForLockRelease(t.Context(), lockPath, 0, 0)
	_, socketErr := os.Stat(sock)

	dialCtx, dialCancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	conn, dialErr := sys.DialIPC(dialCtx, sock)
	dialCancel()

	if conn != nil {
		_ = conn.Close()
	}

	time.AfterFunc(300*time.Millisecond, func() { close(pool.release) })
	start := time.Now()
	startErr := srv.Start(t.Context())
	elapsed := time.Since(start)

	if err := <-closed; err != nil {
		t.Fatal(err)
	}

	if startErr != nil {
		t.Fatalf("replacement daemon: %v", startErr)
	}

	if err := srv.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	if elapsed < 200*time.Millisecond {
		t.Errorf("replacement started before lock release: %v", elapsed)
	}

	if !errors.Is(lockErr, sys.ErrLocked) || !errors.Is(socketErr, os.ErrNotExist) || dialErr == nil {
		t.Fatalf("during subsystem shutdown: lock = %v, socket = %v, dial = %v", lockErr, socketErr, dialErr)
	}
}

// TestStartFailsFastWhenSocketAlive verifies that when a daemon is both holding
// the lock and serving the socket, a second Start fails immediately with
// daemon.ErrAlreadyRunning annotated with the holder pid instead of burning the retry window.
func TestStartFailsFastWhenSocketAlive(t *testing.T) {
	testutils.SetupXDG(t, "lock-test")
	runDir := filepath.Dir(testutil.ShortSocketPath(t, "brain.sock"))
	sock := filepath.Join(runDir, "alive.sock")
	lockPath := filepath.Join(runDir, "alive.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(held)
	}()

	ln, err := sys.ListenIPC(context.Background(), sock)
	if err != nil {
		t.Fatalf("ListenIPC: %v", err)
	}

	acceptDone := make(chan struct{})

	go func() {
		defer close(acceptDone)

		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	defer func() {
		_ = ln.Close()
		<-acceptDone
		_ = sys.CleanupIPC(sock)
	}()

	srv, err := daemon.New(daemon.Config{
		SocketPath:  sock,
		LockPath:    lockPath,
		GatewayPool: gateway.NewPool(),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}

	defer func() {
		_ = srv.Close(context.Background())
	}()

	start := time.Now()

	err = srv.Start(context.Background())
	if !errors.Is(err, daemon.ErrAlreadyRunning) {
		t.Fatalf("Start error = %v, want %v", err, daemon.ErrAlreadyRunning)
	}

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Start took %v with a live socket holder, want fast failure", elapsed)
	}

	if !strings.Contains(err.Error(), fmt.Sprintf("held by pid=%d", os.Getpid())) {
		t.Errorf("Start error = %q, want it to name the holder pid", err)
	}
}
