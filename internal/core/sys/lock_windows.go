//go:build windows

package sys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// lockByteOffset locks a single byte well past any PID text written at byte 0,
// so LockHolderPID can read the file without hitting a mandatory byte-range lock
// violation on Windows.
const lockByteOffset = 0x7FFF0000

func lockOverlapped() windows.Overlapped {
	return windows.Overlapped{
		Offset: lockByteOffset,
	}
}

func openLockHandle(lockPath string) (windows.Handle, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return 0, fmt.Errorf("sys: create lock directory: %w", err)
	}

	pathPtr, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return 0, fmt.Errorf("sys: encode lock path %q: %w", lockPath, err)
	}

	shareMode := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)

	// Passing nil security attributes creates a non-inheritable handle so child
	// processes never retain the lock across exec.
	h, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		shareMode,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return 0, fmt.Errorf("sys: open lock file %q: %w", lockPath, err)
	}

	return h, nil
}

// tryLock opens lockPath and attempts a non-blocking exclusive lock without
// touching the file contents, so probing never clobbers the pid recorded by the
// current holder. On success the caller owns the lock and must release it.
func tryLock(lockPath string) (*os.File, error) {
	h, err := openLockHandle(lockPath)
	if err != nil {
		return nil, err
	}

	ol := lockOverlapped()
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)

	if err := windows.LockFileEx(h, flags, 0, 1, 0, &ol); err != nil {
		_ = windows.CloseHandle(h)

		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, ErrLocked
		}

		return nil, fmt.Errorf("%w: %v", ErrLocked, err)
	}

	return os.NewFile(uintptr(h), lockPath), nil
}

// AcquireLockBlocking opens lockPath (creating parent directories if needed)
// and blocks until an exclusive lock is acquired without modifying the file
// contents.
func AcquireLockBlocking(lockPath string) (*os.File, error) {
	h, err := openLockHandle(lockPath)
	if err != nil {
		return nil, err
	}

	ol := lockOverlapped()
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("sys: lock file %q: %w", lockPath, err)
	}

	return os.NewFile(uintptr(h), lockPath), nil
}

// ReleaseLock unlocks and closes f. It is a no-op if f is nil.
func ReleaseLock(f *os.File) error {
	if f == nil {
		return nil
	}

	ol := lockOverlapped()
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)

	return f.Close()
}
