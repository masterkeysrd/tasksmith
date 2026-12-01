package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

// ShortSocketPath avoids long temporary directory prefixes on macOS.
func ShortSocketPath(t testing.TB, name string) string {
	t.Helper()

	dir, err := os.MkdirTemp("/tmp", "ts-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	path := filepath.Join(dir, name)
	if filepath.Base(name) != name || !filepath.IsLocal(name) || len(path) >= 104 {
		t.Fatalf("invalid socket name: %q", name)
	}

	return path
}
