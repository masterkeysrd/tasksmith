package cmd

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func TestStartupStatusReporter(t *testing.T) {
	var out strings.Builder

	status, clear := newStartupStatusReporter(&out)
	status("starting")
	clear()

	if out.Len() != 0 {
		t.Fatalf("non-terminal output: %q", out.String())
	}

	status, clear = transientStatusLine(&out)
	clear()
	status("waiting")
	status("starting")
	clear()
	clear()

	if got := out.String(); got != "\r\033[2Kwaiting\r\033[2Kstarting\r\033[2K" {
		t.Fatalf("status line: %q", got)
	}
}

func TestWaitForDaemonLockReleaseSkipsMissingLock(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none.sock")
	start := time.Now()

	if err := client.WaitForSocketLockRelease(context.Background(), missing); err != nil {
		t.Fatalf("client.WaitForSocketLockRelease (missing lock): %v", err)
	}

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("client.WaitForSocketLockRelease took %v for a missing lock, want immediate return", elapsed)
	}
}

func TestWaitForDaemonLockReleaseWaitsForHolder(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "d.sock")
	lockPath := client.LockPathForSocket(sock)

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}

	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = sys.ReleaseLock(held)
	}()

	if err := client.WaitForSocketLockRelease(context.Background(), sock); err != nil {
		t.Fatalf("client.WaitForSocketLockRelease: %v", err)
	}
}

func TestWaitForDaemonLockReleaseTimesOut(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "d.sock")
	lockPath := client.LockPathForSocket(sock)

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(held)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	err = client.WaitForSocketLockRelease(ctx, sock)
	if err == nil || !strings.Contains(err.Error(), "release") {
		t.Fatalf("client.WaitForSocketLockRelease error = %v, want lock release timeout", err)
	}
}

func TestWaitForDaemonReadyReportsEarlyChildExit(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "dead.sock")

	c, err := client.New(sock)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	exited := make(chan struct{})
	close(exited)
	spawned := &client.SpawnedDaemon{PID: 4242, Done: exited}

	start := time.Now()

	_, err = client.WaitForSocketHealthy(context.Background(), sock, spawned, client.SpawnWaitTimeout, c.Health)
	if err == nil || !strings.Contains(err.Error(), "exited before becoming healthy") {
		t.Fatalf("WaitForSocketHealthy error = %v, want early-exit message", err)
	}

	if !strings.Contains(err.Error(), "pid=4242") {
		t.Errorf("WaitForSocketHealthy error = %q, want it to name the child pid", err)
	}

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("WaitForSocketHealthy took %v after child exit, want immediate failure", elapsed)
	}
}

func TestWaitForDaemonReadyIsBounded(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "silent.sock")

	c, err := client.New(sock)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	prev := client.SpawnWaitTimeout
	client.SpawnWaitTimeout = 400 * time.Millisecond
	t.Cleanup(func() {
		client.SpawnWaitTimeout = prev
	})

	start := time.Now()

	_, err = client.WaitForSocketHealthy(context.Background(), sock, nil, client.SpawnWaitTimeout, c.Health)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitForSocketHealthy error = %v, want bounded deadline error", err)
	}

	if !strings.Contains(err.Error(), sock) {
		t.Errorf("WaitForSocketHealthy error = %q, want it to name the socket", err)
	}

	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("WaitForSocketHealthy waited %v, want the bounded spawn timeout", elapsed)
	}
}

func TestSocketExplicit(t *testing.T) {
	if (&rootOptions{}).socketExplicit() {
		t.Error("socketExplicit() = true for default options, want false")
	}

	if !(&rootOptions{socket: "/tmp/custom.sock"}).socketExplicit() {
		t.Error("socketExplicit() = false with --socket set, want true")
	}
}

func TestConnectOrStartFailsWhenSpawnedDaemonDies(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "dying.sock")

	// The spawned child's stderr goes to the XDG logs directory; keep it inside
	// the test so nothing is appended to the developer's real daemon-spawn.log.
	testutils.SetupXDG(t, "tasksmith-daemon-lifecycle-test")

	prev := client.SpawnWaitTimeout
	client.SpawnWaitTimeout = 5 * time.Second
	t.Cleanup(func() {
		client.SpawnWaitTimeout = prev
	})

	// Running this test binary with a filter that matches no tests exits
	// immediately without ever serving the socket; the wait must notice the
	// child exit and fail fast instead of hanging until the spawn timeout.
	_, _, err := client.ConnectOrStart(context.Background(), sock, "-test.run=TestZZZNoSuchSpawnTarget")
	if err == nil || !strings.Contains(err.Error(), "exited before becoming healthy") {
		t.Fatalf("ConnectOrStart error = %v, want early-exit failure", err)
	}
}
