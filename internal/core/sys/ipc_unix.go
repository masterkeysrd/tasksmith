//go:build unix

package sys

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

const unixProbeTimeout = 100 * time.Millisecond

// ListenIPC creates a Unix domain socket listener at endpoint with 0600
// permissions. If a socket file already exists, it probes for an active
// listener and fails if one is serving; otherwise it removes the stale socket
// file before binding.
func ListenIPC(ctx context.Context, endpoint string) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := PrepareIPCDir(endpoint); err != nil {
		return nil, fmt.Errorf("sys: create socket directory: %w", err)
	}

	if _, err := os.Lstat(endpoint); err == nil {
		probeCtx, cancel := context.WithTimeout(ctx, unixProbeTimeout)
		conn, dialErr := (&net.Dialer{}).DialContext(probeCtx, "unix", endpoint)
		cancel()

		if dialErr == nil {
			_ = conn.Close()
			return nil, fmt.Errorf("sys: listen unix %q: address already in use", endpoint)
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if err := os.Remove(endpoint); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("sys: remove stale socket %q: %w", endpoint, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("sys: stat socket %q: %w", endpoint, err)
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(ctx, "unix", endpoint)
	if err != nil {
		return nil, fmt.Errorf("sys: listen unix %q: %w", endpoint, err)
	}

	_ = os.Chmod(endpoint, 0o600)

	return ln, nil
}

// DialIPC connects to the Unix domain socket at endpoint.
func DialIPC(ctx context.Context, endpoint string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", endpoint)
}

// IsIPCAlive reports whether a listener is accepting connections on endpoint.
func IsIPCAlive(ctx context.Context, endpoint string) bool {
	conn, err := DialIPC(ctx, endpoint)
	if err != nil {
		return false
	}
	_ = conn.Close()

	return true
}

// CleanupIPC removes the Unix domain socket file at endpoint, ignoring
// [os.ErrNotExist].
func CleanupIPC(endpoint string) error {
	if err := os.Remove(endpoint); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("sys: remove socket %q: %w", endpoint, err)
	}

	return nil
}

// PrepareIPCDir ensures the parent directory of endpoint exists with 0700
// permissions.
func PrepareIPCDir(endpoint string) error {
	return os.MkdirAll(filepath.Dir(endpoint), 0o700)
}
