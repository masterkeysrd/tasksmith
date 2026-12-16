package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/fstest"
	"time"
)

func TestBuiltinSync(t *testing.T) {
	dir := t.TempDir()
	source := fstest.MapFS{
		"skills/demo/SKILL.md":    {Data: []byte("first")},
		"skills/demo/scripts/run": {Data: []byte("script")},
		"obsolete/old.md":         {Data: []byte("old")},
	}

	manifest, err := makeBuiltinManifest(source)
	if err != nil {
		t.Fatal(err)
	}

	if manifest.Files["skills/demo/scripts/run"].Mode != 0755 {
		t.Fatal("script mode")
	}

	if err := syncBuiltinDir(dir, source, manifest); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, ".manifest.json")

	stamp := time.Unix(1000000000, 0)
	if err := os.Chtimes(manifestPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	if err := syncBuiltinDir(dir, source, manifest); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(manifestPath)
	if err != nil || !info.ModTime().Equal(stamp) {
		t.Fatalf("unchanged manifest was rewritten: %v", err)
	}

	file := filepath.Join(dir, "skills", "demo", "SKILL.md")
	if err := os.WriteFile(file, []byte("other"), 0644); err != nil {
		t.Fatal(err)
	}
	delete(source, "obsolete/old.md")

	next, err := makeBuiltinManifest(source)
	if err != nil {
		t.Fatal(err)
	}

	if err := syncBuiltinDir(dir, source, next); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(file)
	if err != nil || string(data) != "first" {
		t.Fatalf("tampering not repaired: %q %v", data, err)
	}

	if _, err := os.Stat(filepath.Join(dir, "obsolete")); !os.IsNotExist(err) {
		t.Fatalf("stale directory remains: %v", err)
	}

	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}

	if err := syncBuiltinDir(dir, source, next); err != nil {
		t.Fatal(err)
	}

	info, err = os.Stat(file)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0644) {
		t.Fatalf("mode not repaired: %v %v", info, err)
	}
}
