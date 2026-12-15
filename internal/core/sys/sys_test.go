package sys_test

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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

func TestListenUnix(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	sockPath := filepath.Join(tmp, "sub", "test.sock")

	ln, err := sys.ListenUnix(ctx, sockPath)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer func() {
		_ = ln.Close()
	}()

	fi, err := os.Stat(sockPath)
	if err != nil {
		t.Fatalf("Stat socket: %v", err)
	}

	if fi.Mode().Type()&os.ModeSocket == 0 {
		t.Fatalf("expected socket file, got %v", fi.Mode())
	}

	if fi.Mode().Perm() != 0o600 {
		t.Errorf("socket permissions = %v, want 0600", fi.Mode().Perm())
	}

	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
	if err != nil {
		t.Fatalf("Dial unix socket: %v", err)
	}
	_ = conn.Close()

	_ = ln.Close()

	// Should remove stale socket and re-listen cleanly
	ln2, err := sys.ListenUnix(ctx, sockPath)
	if err != nil {
		t.Fatalf("ListenUnix second time: %v", err)
	}
	_ = ln2.Close()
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
	child := exec.CommandContext(t.Context(), "sh", "-c", "exit 0")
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

func TestExecDoesNotRetainLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brain.lock")

	lock, err := sys.AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = lock.Close() }()

	child := exec.CommandContext(t.Context(), "cat")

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
