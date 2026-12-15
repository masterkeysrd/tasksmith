//go:build unix

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func openNoFollowRegular(workDir, rel, origPath string) (*os.File, error) {
	root, err := os.Open(workDir)
	if err != nil {
		return nil, err
	}

	defer func() { _ = root.Close() }()

	const flags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY

	cur := root
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		fd, openErr := unix.Openat(int(cur.Fd()), part, flags, 0)
		if cur != root {
			_ = cur.Close()
		}

		if openErr != nil {
			if errors.Is(openErr, unix.ELOOP) {
				return nil, fmt.Errorf("%w: symlink at %q", ErrPathEscape, origPath)
			}

			return nil, openErr
		}

		cur = os.NewFile(uintptr(fd), filepath.Join(cur.Name(), part))
	}

	info, err := cur.Stat()
	if err != nil {
		_ = cur.Close()
		return nil, err
	}

	if !info.Mode().IsRegular() {
		_ = cur.Close()
		return nil, fmt.Errorf("sandbox: %q is not a regular file", origPath)
	}

	return cur, nil
}
