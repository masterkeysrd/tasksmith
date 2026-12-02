package client_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

func TestNonServingLockRecovery(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "brain.sock")

	lock, err := sys.AcquireLock(client.LockPathForSocket(socket))
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = lock.Close() }()

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	err = client.WaitForSocketLockRelease(ctx, socket)
	if !errors.Is(err, context.DeadlineExceeded) ||
		!strings.Contains(err.Error(), fmt.Sprintf("pid=%d is alive", os.Getpid())) ||
		!strings.Contains(err.Error(), "verify") {
		t.Fatalf("unexpected timeout: %v", err)
	}

	if err := sys.ReleaseLock(lock); err != nil {
		t.Fatal(err)
	}

	if err := client.WaitForSocketLockRelease(t.Context(), socket); err != nil {
		t.Fatalf("retry after release: %v", err)
	}
}
