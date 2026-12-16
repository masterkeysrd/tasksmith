package testutils

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

// LinkTestExecutable places a runnable copy or hardlink of the current test
// binary at dir/name (appending .exe on Windows) so tests can spawn fake CLI
// tools that dispatch in TestMain without relying on /bin/sh scripts.
func LinkTestExecutable(tb testing.TB, dir, name string) string {
	tb.Helper()

	exe, err := os.Executable()
	if err != nil {
		tb.Fatalf("os.Executable: %v", err)
	}

	dstName := name
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(dstName), ".exe") {
		dstName += ".exe"
	}

	dst := filepath.Join(dir, dstName)
	if err := fsutils.LinkOrCopy(exe, dst, 0o700); err != nil {
		tb.Fatalf("link test executable %s: %v", dst, err)
	}

	return dst
}
