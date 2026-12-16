package fsutils

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadRegularFile(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{dir, os.DevNull} {
		if _, err := ReadRegularFile(path); err == nil {
			t.Fatalf("accepted non-regular file %q", path)
		}
	}

	if _, err := ReadRegularFile(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}

	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "does-not-exist"), dangling); err == nil {
		if _, err := ReadRegularFile(dangling); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dangling symlink error = %v, want non-ErrNotExist error", err)
		}
	}
}

func TestWriteJSONAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subdir", "config.json")
	if err := WriteJSONAtomic(path, map[string]int{"value": 1}, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteJSONAtomic(path, make(chan int), 0o644); err == nil {
		t.Fatal("accepted unsupported JSON value")
	}

	got, err := ReadRegularFile(path)
	if err != nil || string(got) != "{\n  \"value\": 1\n}\n" {
		t.Fatalf("read after failed write: %q, %v", got, err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode: got %o, want 600", info.Mode().Perm())
	}
}

func TestCleanPathEmpty(t *testing.T) {
	for _, input := range []string{"", "   ", "\t\n"} {
		_, err := CleanPath(input)
		if !errors.Is(err, ErrEmptyPath) {
			t.Errorf("CleanPath(%q) = %v, want ErrEmptyPath", input, err)
		}
	}
}

func TestCleanPathValid(t *testing.T) {
	tmp := t.TempDir()

	subDir := filepath.Join(tmp, "sub")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	symlink := filepath.Join(tmp, "sym")
	if err := os.Symlink(subDir, symlink); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	cleanedSub, err := CleanPath(subDir)
	if err != nil {
		t.Fatalf("CleanPath(%q): %v", subDir, err)
	}

	cleanedSym, err := CleanPath(symlink)
	if err != nil {
		t.Fatalf("CleanPath(%q): %v", symlink, err)
	}

	if cleanedSym != cleanedSub {
		t.Errorf("CleanPath(symlink) = %q, want %q", cleanedSym, cleanedSub)
	}
}

func TestExpandAndCleanPath(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "mock", "home", "testuser")
	base := filepath.Join(home, "project")
	absPath := filepath.Join(root, "abs", "path.txt")

	tests := []struct {
		target   string
		baseDir  string
		homeDir  string
		expected string
	}{
		{"", base, home, base},
		{"~", base, home, home},
		{"~/", base, home, home},
		{"~/docs", base, home, filepath.Join(home, "docs")},
		{"file.txt", base, home, filepath.Join(base, "file.txt")},
		{"./sub/file.txt", base, home, filepath.Join(base, "sub", "file.txt")},
		{"../other.txt", base, home, filepath.Join(home, "other.txt")},
		{absPath, base, home, absPath},
		{"relative.txt", "", home, "relative.txt"},
		{"~/file.txt", base, "", filepath.Join(base, "~", "file.txt")},
	}

	for _, tt := range tests {
		got := ExpandAndCleanPath(tt.target, tt.baseDir, tt.homeDir)
		if got != tt.expected {
			t.Errorf(
				"ExpandAndCleanPath(%q, %q, %q) = %q, want %q",
				tt.target,
				tt.baseDir,
				tt.homeDir,
				got,
				tt.expected,
			)
		}
	}
}

func TestIsInsideDir(t *testing.T) {
	tests := []struct {
		target   string
		dir      string
		expected bool
	}{
		{"/a/b/c", "/a/b", true},
		{"/a/b", "/a/b", true},
		{"/a/b/", "/a/b", true},
		{"/a/b/c/d", "/a/b", true},
		{"/a/bc", "/a/b", false},
		{"/a", "/a/b", false},
		{"/other/path", "/a/b", false},
		{"/any/file", "/", true},
		{"/", "/", true},
	}

	for _, tt := range tests {
		got := IsInsideDir(tt.target, tt.dir)
		if got != tt.expected {
			t.Errorf("IsInsideDir(%q, %q) = %t, want %t", tt.target, tt.dir, got, tt.expected)
		}
	}
}

func TestNormalizePathAndRelPath(t *testing.T) {
	if got := NormalizePath(""); got != "" {
		t.Errorf("NormalizePath(\"\") = %q, want \"\"", got)
	}

	if got := NormalizePath("   "); got != "" {
		t.Errorf("NormalizePath(\"   \") = %q, want \"\"", got)
	}

	base := filepath.Join(string(filepath.Separator), "tmp", "base")
	target := filepath.Join(base, "sub", "file.txt")

	dirty := filepath.Join(base, "foo", "..", "bar") + string(filepath.Separator)
	wantBar := filepath.Join(base, "bar")

	if got := NormalizePath(dirty); got != wantBar {
		t.Errorf("NormalizePath(%q) = %q, want %q", dirty, got, wantBar)
	}

	if !PathsEqual(dirty, wantBar) {
		t.Error("expected PathsEqual to match equivalent cleaned paths")
	}

	rel, ok := RelPath(base, target)
	if !ok || rel != filepath.Join("sub", "file.txt") {
		t.Errorf("RelPath(%q, %q) = (%q, %t), want (%q, true)", base, target, rel, ok, filepath.Join("sub", "file.txt"))
	}

	sameRel, sameOK := RelPath(base, base)
	if !sameOK || sameRel != "." {
		t.Errorf("RelPath(%q, %q) = (%q, %t), want (\".\", true)", base, base, sameRel, sameOK)
	}
}

func TestPortablePath(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "mock", "home", "user")
	root := filepath.Join(home, "project")

	tests := []struct {
		target   string
		rootDir  string
		homeDir  string
		expected string
	}{
		{"", root, home, ""},
		{filepath.Join(root, ".agents", "skills", "loom"), root, home, filepath.Join(".agents", "skills", "loom")},
		{root, root, home, "."},
		{
			filepath.Join(home, ".config", "tasksmith", "skills", "custom"),
			root,
			home,
			filepath.Join("~", ".config", "tasksmith", "skills", "custom"),
		},
		{
			filepath.Join(string(filepath.Separator), "opt", "global", "skill"),
			root,
			home,
			filepath.Join(string(filepath.Separator), "opt", "global", "skill"),
		},
		{"relative/path/skill", "", "", filepath.Join("relative", "path", "skill")},
	}

	for _, tt := range tests {
		got := PortablePath(tt.target, tt.rootDir, tt.homeDir)
		if got != tt.expected {
			t.Errorf("PortablePath(%q, %q, %q) = %q, want %q", tt.target, tt.rootDir, tt.homeDir, got, tt.expected)
		}
	}
}

func TestResolveDeepestExisting(t *testing.T) {
	base := t.TempDir()

	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(realDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(base, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	realBase, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	realBase = filepath.Clean(realBase)

	if got := ResolveDeepestExisting(filepath.Join(link, "nested")); got != filepath.Join(realBase, "nested") {
		t.Errorf("existing leaf = %q, want %q", got, filepath.Join(realBase, "nested"))
	}

	missing := filepath.Join(link, "nested", "future.env")
	if got := ResolveDeepestExisting(missing); got != filepath.Join(realBase, "nested", "future.env") {
		t.Errorf("missing leaf = %q, want ancestor-resolved %q", got, filepath.Join(realBase, "nested", "future.env"))
	}

	deepMissing := filepath.Join(link, "nope", "still-nope")
	if got := ResolveDeepestExisting(deepMissing); got != filepath.Join(realBase, "nope", "still-nope") {
		t.Errorf("deep missing chain = %q, want %q", got, filepath.Join(realBase, "nope", "still-nope"))
	}
}

func TestWriteFileAtomicCopyFileAndLinkOrCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	payload := []byte("hello atomic world")

	if err := WriteFileAtomic(src, payload, 0o644); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}

	got, err := os.ReadFile(src)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("ReadFile(src) = (%q, %v)", got, err)
	}

	copied := filepath.Join(dir, "copied.bin")
	if err := CopyFile(src, copied, 0o644); err != nil {
		t.Fatalf("CopyFile: %v", err)
	}

	gotCopy, err := os.ReadFile(copied)
	if err != nil || string(gotCopy) != string(payload) {
		t.Fatalf("ReadFile(copied) = (%q, %v)", gotCopy, err)
	}
	srcInfo, _ := os.Stat(src)

	copyInfo, _ := os.Stat(copied)
	if os.SameFile(srcInfo, copyInfo) {
		t.Fatal("CopyFile should produce an independent file, not a hardlink")
	}

	linked := filepath.Join(dir, "linked.bin")
	if err := LinkOrCopy(src, linked, 0o644); err != nil {
		t.Fatalf("LinkOrCopy: %v", err)
	}

	linkInfo, _ := os.Stat(linked)
	if !os.SameFile(srcInfo, linkInfo) {
		t.Fatal("LinkOrCopy should hardlink when on same filesystem")
	}
}

func TestEnsureSymlink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")

	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}

	linkPath := filepath.Join(base, "nested", "link")
	if err := EnsureSymlink(target, linkPath, 0o700); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}

		t.Fatalf("EnsureSymlink: %v", err)
	}

	got, err := os.Readlink(linkPath)
	if err != nil || got != target {
		t.Fatalf("Readlink = (%q, %v), want %q", got, err, target)
	}

	if err := EnsureSymlink(target, linkPath, 0o700); err != nil {
		t.Fatalf("repeat EnsureSymlink: %v", err)
	}

	other := filepath.Join(base, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := EnsureSymlink(other, linkPath, 0o700); err != nil {
		t.Fatalf("replace stale EnsureSymlink: %v", err)
	}

	got, err = os.Readlink(linkPath)
	if err != nil || got != other {
		t.Fatalf("replaced Readlink = (%q, %v), want %q", got, err, other)
	}

	realFile := filepath.Join(base, "real.txt")
	if err := os.WriteFile(realFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := EnsureSymlink(target, realFile, 0o700); err == nil {
		t.Fatal("expected EnsureSymlink to reject existing non-symlink file")
	}

	if err := EnsureSymlink("", linkPath, 0o700); !errors.Is(err, ErrEmptyPath) {
		t.Fatalf("empty target error = %v, want ErrEmptyPath", err)
	}

	if err := EnsureSymlink(target, " ", 0o700); !errors.Is(err, ErrEmptyPath) {
		t.Fatalf("empty linkPath error = %v, want ErrEmptyPath", err)
	}
}

func TestUpdateJSONObjectFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "settings.json")

	// Missing file creates parent directory, writes unescaped JSON with 0600 perms.
	if err := UpdateJSONObjectFile(path, 0o600, func(doc map[string]json.RawMessage) error {
		raw, err := MarshalRawJSON("Bot <bot@example.com>")
		if err != nil {
			return err
		}

		doc["author"] = raw

		return nil
	}); err != nil {
		t.Fatalf("UpdateJSONObjectFile (create): %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}

	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("mode = %o, want 0600", perm)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}

	if !strings.Contains(string(raw), "Bot <bot@example.com>") || strings.Contains(string(raw), `\u003c`) {
		t.Fatalf("expected unescaped angle brackets, got:\n%s", raw)
	}

	// Updating another section preserves existing keys.
	if err := UpdateJSONObjectFile(path, 0o600, func(doc map[string]json.RawMessage) error {
		doc["extra"] = json.RawMessage(`{"enabled":true}`)
		return nil
	}); err != nil {
		t.Fatalf("UpdateJSONObjectFile (preserve): %v", err)
	}

	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read preserved settings.json: %v", err)
	}

	content := string(raw)
	if !strings.Contains(content, `"author": "Bot <bot@example.com>"`) || !strings.Contains(content, `"extra"`) {
		t.Fatalf("expected both sections preserved, got:\n%s", content)
	}

	// Empty and JSON-null files start cleanly from an empty object map.
	for _, seed := range []string{"   \n", "null\n"} {
		if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := UpdateJSONObjectFile(path, 0o600, func(doc map[string]json.RawMessage) error {
			doc["ok"] = json.RawMessage(`true`)
			return nil
		}); err != nil {
			t.Fatalf("UpdateJSONObjectFile (seed=%q): %v", seed, err)
		}

		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(after), `"ok": true`) {
			t.Fatalf("unexpected content after seed %q:\n%s", seed, after)
		}
	}

	// Callback error aborts without modifying the file.
	beforeErr, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	sentinel := errors.New("abort update")
	if err := UpdateJSONObjectFile(path, 0o600, func(doc map[string]json.RawMessage) error {
		doc["mutated"] = json.RawMessage(`true`)
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}

	afterErr, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if string(afterErr) != string(beforeErr) {
		t.Fatalf("file modified despite update error:\nbefore:\n%s\nafter:\n%s", beforeErr, afterErr)
	}
}
