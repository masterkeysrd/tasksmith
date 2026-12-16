//go:build windows

package sys

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const pipeBufferSize = 64 * 1024

func currentUserSID() (string, error) {
	tok := windows.GetCurrentProcessToken()

	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("sys: get current process token user: %w", err)
	}

	return tu.User.Sid.String(), nil
}

// ListenIPC creates a Windows Named Pipe listener for endpoint secured with an
// owner-only SDDL DACL. Explicit `\\.\pipe\...` endpoints are used directly;
// filesystem paths are deterministically hashed to `\\.\pipe\tasksmith-<hash>`.
func ListenIPC(ctx context.Context, endpoint string) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	userSID, err := currentUserSID()
	if err != nil {
		return nil, err
	}

	pipeName := WindowsPipeName(endpoint)
	cfg := &winio.PipeConfig{
		SecurityDescriptor: fmt.Sprintf("D:P(A;;GA;;;%s)", userSID),
		InputBufferSize:    pipeBufferSize,
		OutputBufferSize:   pipeBufferSize,
	}

	ln, err := winio.ListenPipe(pipeName, cfg)
	if err != nil {
		return nil, fmt.Errorf("sys: listen pipe %q: %w", pipeName, err)
	}

	return ln, nil
}

// DialIPC connects to the Windows Named Pipe resolved from endpoint.
func DialIPC(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, WindowsPipeName(endpoint))
}

// IsIPCAlive reports whether a Named Pipe server is active at endpoint.
func IsIPCAlive(ctx context.Context, endpoint string) bool {
	if ctx.Err() != nil {
		return false
	}

	conn, err := DialIPC(ctx, endpoint)
	if err == nil {
		_ = conn.Close()
		return true
	}

	return errors.Is(err, windows.ERROR_PIPE_BUSY) ||
		errors.Is(err, winio.ErrTimeout) ||
		errors.Is(err, context.DeadlineExceeded)
}

// CleanupIPC is a no-op on Windows because Named Pipes are kernel-managed and
// destroyed when all handles close.
func CleanupIPC(_ string) error {
	return nil
}

// PrepareIPCDir ensures the parent directory for non-pipe endpoints exists so a
// sibling lockfile can be created. Explicit `\\.\pipe\...` endpoints require no
// directory.
func PrepareIPCDir(endpoint string) error {
	if IsWindowsPipePath(endpoint) {
		return nil
	}

	return os.MkdirAll(filepath.Dir(endpoint), 0o700)
}
