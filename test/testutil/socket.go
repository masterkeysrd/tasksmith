package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// ShortSocketPath avoids long temporary directory prefixes on macOS.
func ShortSocketPath(t testing.TB, name string) string {
	t.Helper()

	if filepath.Base(name) != name || !filepath.IsLocal(name) {
		t.Fatalf("invalid socket name: %q", name)
	}

	if runtime.GOOS == "windows" {
		return filepath.Join(t.TempDir(), name)
	}

	dir, err := os.MkdirTemp("/tmp", "ts-*")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove socket directory: %v", err)
		}
	})

	path := filepath.Join(dir, name)
	if len(path) >= 104 {
		t.Fatalf("invalid socket name: %q", name)
	}

	return path
}
