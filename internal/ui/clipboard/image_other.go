//go:build !unix

package clipboard

import "os"

func openRegularNoBlock(path string) (*os.File, error) {
	return os.Open(path)
}
