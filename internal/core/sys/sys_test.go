package sys_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

func TestAcquireAndReleaseLock(t *testing.T) {
	tmp := t.TempDir()
	lockPath := filepath.Join(tmp, "sub", "test.lock")

	f1, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock 1: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(f1)
	}()

	f2, err := sys.AcquireLock(lockPath)
	if !errors.Is(err, sys.ErrLocked) {
		if f2 != nil {
			_ = sys.ReleaseLock(f2)
		}
		t.Fatalf("AcquireLock 2 = %v, want ErrLocked", err)
	}

	if err := sys.ReleaseLock(f1); err != nil {
		t.Fatalf("ReleaseLock: %v", err)
	}

	f3, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock 3 after release: %v", err)
	}
	_ = sys.ReleaseLock(f3)
}

func TestListenIPC(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	endpoint := filepath.Join(tmp, "sub", "test.sock")

	if runtime.GOOS != "windows" && len(endpoint) >= 100 {
		shortDir, err := os.MkdirTemp("/tmp", "ts-ipc-*")
		if err != nil {
			shortDir, err = os.MkdirTemp(".", "ts-ipc-*")
			if err != nil {
				t.Fatalf("MkdirTemp: %v", err)
			}
		}

		t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
		endpoint = filepath.Join(shortDir, "sub", "test.sock")
	}

	if err := sys.PrepareIPCDir(endpoint); err != nil {
		t.Fatalf("PrepareIPCDir: %v", err)
	}

	ln, err := sys.ListenIPC(ctx, endpoint)
	if err != nil {
		t.Fatalf("ListenIPC: %v", err)
	}

	defer func() {
		_ = ln.Close()
		_ = sys.CleanupIPC(endpoint)
	}()

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(endpoint)
		if err != nil {
			t.Fatalf("Stat socket: %v", err)
		}

		if fi.Mode().Type()&os.ModeSocket == 0 {
			t.Fatalf("expected socket file, got %v", fi.Mode())
		}

		if fi.Mode().Perm() != 0o600 {
			t.Errorf("socket permissions = %v, want 0600", fi.Mode().Perm())
		}
	}

	if dup, dupErr := sys.ListenIPC(ctx, endpoint); dupErr == nil {
		_ = dup.Close()
		t.Fatal("ListenIPC on active endpoint succeeded, want error")
	}

	accepted := make(chan error, 1)

	go func() {
		conn, acceptErr := ln.Accept()
		if conn != nil {
			_ = conn.Close()
		}

		accepted <- acceptErr
	}()

	conn, err := sys.DialIPC(ctx, endpoint)
	if err != nil {
		t.Fatalf("DialIPC: %v", err)
	}
	_ = conn.Close()

	if acceptErr := <-accepted; acceptErr != nil {
		t.Fatalf("Accept: %v", acceptErr)
	}

	if err := ln.Close(); err != nil {
		t.Fatalf("Close listener: %v", err)
	}

	// Re-listening without explicit CleanupIPC should recover from any stale
	// socket file on Unix and rebind cleanly on all platforms.
	ln2, err := sys.ListenIPC(ctx, endpoint)
	if err != nil {
		t.Fatalf("ListenIPC second time: %v", err)
	}

	_ = ln2.Close()

	if err := sys.CleanupIPC(endpoint); err != nil {
		t.Fatalf("CleanupIPC: %v", err)
	}

	if err := sys.CleanupIPC(endpoint); err != nil {
		t.Fatalf("CleanupIPC idempotent: %v", err)
	}
}

func TestIsWindowsPipePath(t *testing.T) {
	tests := []struct {
		endpoint string
		want     bool
	}{
		{endpoint: `\\.\pipe\tasksmith-dev`, want: true},
		{endpoint: `  \\.\PIPE\MyPipe  `, want: true},
		{endpoint: `\\.\Pipe\sub\pipe`, want: true},
		{endpoint: `C:\Users\alice\brain.sock`, want: false},
		{endpoint: `/run/tasksmith/brain.sock`, want: false},
		{endpoint: `\\.\pipe`, want: false},
		{endpoint: "", want: false},
	}

	for _, tc := range tests {
		if got := sys.IsWindowsPipePath(tc.endpoint); got != tc.want {
			t.Errorf("IsWindowsPipePath(%q) = %t, want %t", tc.endpoint, got, tc.want)
		}
	}
}

func TestWindowsPipeName(t *testing.T) {
	t.Run("explicit pipe passthrough", func(t *testing.T) {
		got := sys.WindowsPipeName(`  \\.\PIPE\tasksmith-custom  `)
		want := `\\.\pipe\tasksmith-custom`

		if got != want {
			t.Errorf("WindowsPipeName explicit = %q, want %q", got, want)
		}
	})

	t.Run("deterministic and case-insensitive path hashing", func(t *testing.T) {
		upper := sys.WindowsPipeName(`C:\Foo\brain.sock`)
		lower := sys.WindowsPipeName(`c:\foo\brain.sock`)
		other := sys.WindowsPipeName(`C:\Bar\brain.sock`)

		if !strings.HasPrefix(upper, `\\.\pipe\tasksmith-`) {
			t.Fatalf("WindowsPipeName = %q, want \\\\.\\pipe\\tasksmith- prefix", upper)
		}

		if upper != lower {
			t.Errorf("WindowsPipeName case mismatch: %q != %q", upper, lower)
		}

		if upper == other {
			t.Errorf("WindowsPipeName collision for distinct paths: both %q", upper)
		}

		if len(upper) != len(`\\.\pipe\tasksmith-`)+16 {
			t.Errorf("WindowsPipeName length = %d (%q), want 16-char hex digest suffix", len(upper), upper)
		}
	})
}

func TestAcquireLockRecordsHolderPID(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "pid.lock")

	f, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(f)
	}()

	pid, ok := sys.LockHolderPID(lockPath)
	if !ok {
		t.Fatalf("LockHolderPID(%q) not found", lockPath)
	}

	if pid != os.Getpid() {
		t.Errorf("LockHolderPID = %d, want %d", pid, os.Getpid())
	}
}

func TestLockHolderPIDInvalid(t *testing.T) {
	tmp := t.TempDir()

	if _, ok := sys.LockHolderPID(filepath.Join(tmp, "missing.lock")); ok {
		t.Error("LockHolderPID on missing file = true, want false")
	}

	garbage := filepath.Join(tmp, "garbage.lock")
	if err := os.WriteFile(garbage, []byte("not-a-pid\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, ok := sys.LockHolderPID(garbage); ok {
		t.Error("LockHolderPID on garbage content = true, want false")
	}
}

func TestLockRecoveryHint(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	child := exec.CommandContext(t.Context(), exe, "-test.run=^$")
	if err := child.Run(); err != nil {
		t.Fatalf("run child: %v", err)
	}

	pid := strconv.Itoa(child.Process.Pid)
	tests := []struct {
		name    string
		missing bool
		content string
		want    string
	}{
		{
			name:    "missing",
			missing: true,
			want:    "no valid recorded PID",
		},
		{name: "empty", want: "no valid recorded PID"},
		{
			name:    "corrupt",
			content: "not-a-pid\n",
			want:    "no valid recorded PID",
		},
		{
			name:    "exited child",
			content: pid + "\n",
			want:    "recorded pid=" + pid + " no longer exists",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lockPath := filepath.Join(t.TempDir(), "brain.lock")
			if !tc.missing {
				if err := os.WriteFile(lockPath, []byte(tc.content), 0o600); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
			}

			if hint := sys.LockRecoveryHint(lockPath); !strings.Contains(hint, tc.want) {
				t.Errorf("LockRecoveryHint = %q, want it to contain %q", hint, tc.want)
			}
		})
	}
}

func TestAcquireLockWithRetryAcquiresAfterRelease(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "retry.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}

	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = sys.ReleaseLock(held)
	}()

	f, err := sys.AcquireLockWithRetry(context.Background(), lockPath, 3*time.Second, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("AcquireLockWithRetry: %v", err)
	}
	_ = sys.ReleaseLock(f)
}

func TestAcquireLockWithRetryTimesOut(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "retry-timeout.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(held)
	}()

	start := time.Now()

	f, err := sys.AcquireLockWithRetry(context.Background(), lockPath, 200*time.Millisecond, 20*time.Millisecond)
	if f != nil {
		_ = sys.ReleaseLock(f)
	}

	if !errors.Is(err, sys.ErrLocked) {
		t.Fatalf("AcquireLockWithRetry = %v, want ErrLocked", err)
	}

	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Errorf("AcquireLockWithRetry returned after %v, want >= 200ms", elapsed)
	}
}

func TestWaitForLockRelease(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "wait.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}

	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = sys.ReleaseLock(held)
	}()

	if err := sys.WaitForLockRelease(context.Background(), lockPath, 3*time.Second, 20*time.Millisecond); err != nil {
		t.Fatalf("WaitForLockRelease: %v", err)
	}
}

func TestWaitForLockReleaseTimesOutWhileHeld(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "wait-timeout.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(held)
	}()

	if err := sys.WaitForLockRelease(
		context.Background(),
		lockPath,
		200*time.Millisecond,
		20*time.Millisecond,
	); !errors.Is(
		err,
		sys.ErrLocked,
	) {
		t.Fatalf("WaitForLockRelease = %v, want ErrLocked", err)
	}
}

func TestWaitForLockReleaseDoesNotClobberHolderPID(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "nopid.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(held)
	}()

	// Stand in for a different holder's recorded pid; a waiting probe must not
	// overwrite it.
	if err := os.WriteFile(lockPath, []byte("999999\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := sys.WaitForLockRelease(
		context.Background(),
		lockPath,
		150*time.Millisecond,
		20*time.Millisecond,
	); !errors.Is(
		err,
		sys.ErrLocked,
	) {
		t.Fatalf("WaitForLockRelease = %v, want ErrLocked", err)
	}

	pid, ok := sys.LockHolderPID(lockPath)
	if !ok || pid != 999999 {
		t.Errorf("LockHolderPID after waiting = (%d, %v), want (999999, true)", pid, ok)
	}
}

func TestExecDoesNotRetainLockHelper(t *testing.T) {
	if os.Getenv("TASKSMITH_SYS_TEST_WAIT_STDIN") != "1" {
		return
	}

	buf := make([]byte, 16)
	_, _ = os.Stdin.Read(buf)
}

func TestExecDoesNotRetainLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brain.lock")

	lock, err := sys.AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = lock.Close() }()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	child := exec.CommandContext(t.Context(), exe, "-test.run=^TestExecDoesNotRetainLockHelper$")
	child.Env = append(os.Environ(), "TASKSMITH_SYS_TEST_WAIT_STDIN=1")

	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := child.Start(); err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = stdin.Close()
		_ = child.Wait()
	}()

	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	if err := sys.WaitForLockRelease(t.Context(), path, 0, 0); err != nil {
		t.Fatalf("child retained lock after parent closed its descriptor: %v", err)
	}
}

func TestAcquireLockBlocking(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "sub", "history.lock")

	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(lockPath, []byte("keep-me\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	f1, err := sys.AcquireLockBlocking(lockPath)
	if err != nil {
		t.Fatalf("AcquireLockBlocking 1: %v", err)
	}

	data, err := os.ReadFile(lockPath)
	if err != nil {
		_ = sys.ReleaseLock(f1)
		t.Fatal(err)
	}

	if string(data) != "keep-me\n" {
		_ = sys.ReleaseLock(f1)
		t.Fatalf("AcquireLockBlocking modified file contents: got %q, want %q", string(data), "keep-me\n")
	}

	acquired := make(chan *os.File, 1)
	errCh := make(chan error, 1)

	go func() {
		f2, lockErr := sys.AcquireLockBlocking(lockPath)
		if lockErr != nil {
			errCh <- lockErr
			return
		}

		acquired <- f2
	}()

	select {
	case f2 := <-acquired:
		_ = sys.ReleaseLock(f2)
		_ = sys.ReleaseLock(f1)
		t.Fatal("AcquireLockBlocking 2 acquired while lock was still held")
	case lockErr := <-errCh:
		_ = sys.ReleaseLock(f1)
		t.Fatalf("AcquireLockBlocking 2: %v", lockErr)
	case <-time.After(100 * time.Millisecond):
	}

	if err := sys.ReleaseLock(f1); err != nil {
		t.Fatalf("ReleaseLock 1: %v", err)
	}

	select {
	case f2 := <-acquired:
		if err := sys.ReleaseLock(f2); err != nil {
			t.Fatalf("ReleaseLock 2: %v", err)
		}
	case lockErr := <-errCh:
		t.Fatalf("AcquireLockBlocking 2 after release: %v", lockErr)
	case <-time.After(3 * time.Second):
		t.Fatal("AcquireLockBlocking 2 did not unblock after ReleaseLock")
	}
}

func TestDetachSysProcAttr(t *testing.T) {
	attr := sys.DetachSysProcAttr()
	if attr == nil {
		t.Fatal("DetachSysProcAttr() = nil, want non-nil")
	}
}

func TestIsPIDAlive(t *testing.T) {
	if !sys.IsPIDAlive(os.Getpid()) {
		t.Errorf("IsPIDAlive(%d) = false, want true for current process", os.Getpid())
	}

	for _, pid := range []int{0, -1} {
		if sys.IsPIDAlive(pid) {
			t.Errorf("IsPIDAlive(%d) = true, want false", pid)
		}
	}
}
