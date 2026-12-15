//go:build windows

package fsutils

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const windowsRenameAttempts = 5

func isTransientRenameErr(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

func retryWindowsRename(op func() error) error {
	var err error

	for attempt := range windowsRenameAttempts {
		err = op()
		if err == nil || !isTransientRenameErr(err) {
			return err
		}

		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}

	return err
}

func renameFile(src, dst string) error {
	return retryWindowsRename(func() error {
		return os.Rename(src, dst)
	})
}

func renameFileInRoot(root *os.Root, src, dst string) error {
	return retryWindowsRename(func() error {
		return root.Rename(src, dst)
	})
}
