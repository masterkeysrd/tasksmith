//go:build unix

package clipboard

import (
	"os"
	"syscall"
)

func openRegularNoBlock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
}
