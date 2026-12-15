//go:build unix

package fsutils

import "os"

func renameFile(src, dst string) error {
	return os.Rename(src, dst)
}

func renameFileInRoot(root *os.Root, src, dst string) error {
	return root.Rename(src, dst)
}
