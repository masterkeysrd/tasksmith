//go:build windows

package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func openNoFollowRegular(workDir, rel, origPath string) (*os.File, error) {
	parts := strings.Split(filepath.Clean(rel), string(filepath.Separator))
	filtered := make([]string, 0, len(parts))

	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}

		filtered = append(filtered, part)
	}

	if len(filtered) == 0 {
		return nil, fmt.Errorf("sandbox: %q is not a regular file", origPath)
	}

	curPath := workDir
	for i, part := range filtered {
		curPath = filepath.Join(curPath, part)

		p16, err := windows.UTF16PtrFromString(curPath)
		if err != nil {
			return nil, fmt.Errorf("sandbox: encode path %q: %w", curPath, err)
		}

		h, err := windows.CreateFile(
			p16,
			windows.GENERIC_READ,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
			0,
		)
		if err != nil {
			return nil, &os.PathError{Op: "open", Path: curPath, Err: err}
		}

		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			_ = windows.CloseHandle(h)
			return nil, &os.PathError{Op: "stat", Path: curPath, Err: err}
		}

		if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("%w: symlink at %q", ErrPathEscape, origPath)
		}

		isLast := i == len(filtered)-1
		if !isLast {
			isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
			_ = windows.CloseHandle(h)

			if !isDir {
				return nil, &os.PathError{Op: "open", Path: curPath, Err: windows.ERROR_DIRECTORY}
			}

			continue
		}

		ft, err := windows.GetFileType(h)
		if err != nil ||
			ft != windows.FILE_TYPE_DISK ||
			info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("sandbox: %q is not a regular file", origPath)
		}

		return os.NewFile(uintptr(h), curPath), nil
	}

	return nil, fmt.Errorf("sandbox: %q is not a regular file", origPath)
}
