//go:build unix

package sys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// tryLock opens lockPath and attempts a non-blocking exclusive flock without
// touching the file contents, so probing never clobbers the pid recorded by the
// current holder. On success the caller owns the lock and must release it.
func tryLock(lockPath string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("sys: create lock directory: %w", err)
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sys: open lock file %q: %w", lockPath, err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()

		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrLocked
		}

		return nil, fmt.Errorf("%w: %v", ErrLocked, err)
	}

	return f, nil
}

// AcquireLockBlocking opens lockPath (creating parent directories if needed)
// and blocks until an exclusive lock is acquired without modifying the file
// contents.
func AcquireLockBlocking(lockPath string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("sys: create lock directory: %w", err)
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sys: open lock file %q: %w", lockPath, err)
	}

	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}

	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("sys: lock file %q: %w", lockPath, err)
	}

	return f, nil
}

// ReleaseLock unlocks and closes f. It is a no-op if f is nil.
func ReleaseLock(f *os.File) error {
	if f == nil {
		return nil
	}

	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)

	return f.Close()
}
