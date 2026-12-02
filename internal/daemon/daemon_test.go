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
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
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
