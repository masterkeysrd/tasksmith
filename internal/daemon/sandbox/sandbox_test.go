package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestConfigValidateAndFingerprint(t *testing.T) {
	tmpDir := t.TempDir()

	tmpFile := filepath.Join(tmpDir, "file.txt")
	if err := os.WriteFile(tmpFile, []byte("hi"), 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	var nilCfg *Config
	if err := nilCfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for nil config, got %v", err)
	}

	cases := []struct {
		name string
		cfg  Config
	}{
		{
			name: "missing work_dir",
			cfg:  Config{Mode: ModeLocal},
		},
		{
			name: "relative work_dir",
			cfg:  Config{Mode: ModeLocal, WorkDir: "relative/path"},
		},
		{
			name: "non-existent work_dir",
			cfg:  Config{Mode: ModeLocal, WorkDir: filepath.Join(tmpDir, "does-not-exist")},
		},
		{
			name: "work_dir is a file",
			cfg:  Config{Mode: ModeLocal, WorkDir: tmpFile},
		},
		{
			name: "unsupported mode",
			cfg:  Config{Mode: Mode("docker"), WorkDir: tmpDir},
		},
		{
			name: "negative timeout",
			cfg:  Config{Mode: ModeLocal, WorkDir: tmpDir, DefaultTimeout: -1 * time.Second},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
		})
	}

	cfgA := Config{
		Mode:    ModeLocal,
		WorkDir: tmpDir,
		Env:     map[string]string{"B": "2", "A": "1"},
		Network: NetworkPolicy{
			AllowedHosts: []string{"*.example.com", "api.openai.com"},
			BlockedHosts: []string{"evil.com", "bad.org"},
		},
	}
	cfgB := Config{
		WorkDir: tmpDir, // Mode defaults to ModeLocal
		Env:     map[string]string{"A": "1", "B": "2"},
		Network: NetworkPolicy{
			AllowedHosts: []string{"api.openai.com", "*.example.com"},
			BlockedHosts: []string{"bad.org", "evil.com"},
		},
	}

	if err := cfgA.Validate(); err != nil {
		t.Fatalf("unexpected validate error: %v", err)
	}

	if cfgA.Fingerprint() != cfgB.Fingerprint() {
		t.Fatalf("expected identical fingerprints, got %s vs %s", cfgA.Fingerprint(), cfgB.Fingerprint())
	}

	cfgPathsA := Config{
		Mode:    ModeLocal,
		WorkDir: tmpDir,
		Filesystem: FilesystemPolicy{
			DeniedReadPaths:  []string{"/tmp/fake-home/u/.ssh", "/tmp/fake-home/u/.aws"},
			DeniedWritePaths: []string{"/ws/.agents", "/ws/.git/hooks"},
		},
	}
	cfgPathsB := Config{
		Mode:    ModeLocal,
		WorkDir: tmpDir,
		Filesystem: FilesystemPolicy{
			DeniedReadPaths:  []string{"/tmp/fake-home/u/.aws", "/tmp/fake-home/u/.ssh"},
			DeniedWritePaths: []string{"/ws/.git/hooks", "/ws/.agents"},
		},
	}
	cfgPathsDifferent := Config{
		Mode:    ModeLocal,
		WorkDir: tmpDir,
		Filesystem: FilesystemPolicy{
			DeniedReadPaths: []string{"/tmp/fake-home/u/.gnupg"},
		},
	}

	if cfgPathsA.Fingerprint() != cfgPathsB.Fingerprint() {
		t.Fatalf("filesystem policy order must not change fingerprint")
	}

	if cfgPathsA.Fingerprint() == cfgPathsDifferent.Fingerprint() {
		t.Fatalf("different filesystem policies must produce different fingerprints")
	}

	cfgReopen := Config{
		Mode:    ModeLocal,
		WorkDir: tmpDir,
		Filesystem: FilesystemPolicy{
			DeniedReadPaths:  []string{"/tmp/fake-home/u/.ssh", "/tmp/fake-home/u/.aws"},
			DeniedWritePaths: []string{"/ws/.agents", "/ws/.git/hooks"},
			ReopenWriteUnder: []string{"/tmp/xdg/tasksmith"},
		},
	}

	if cfgPathsA.Fingerprint() == cfgReopen.Fingerprint() {
		t.Fatalf("ReopenWriteUnder must affect config fingerprint")
	}

	raw, err := json.Marshal(cfgReopen.Filesystem)
	if err != nil {
		t.Fatalf("json.Marshal FilesystemPolicy: %v", err)
	}

	if strings.Contains(string(raw), "tasksmith") || strings.Contains(string(raw), "reopen") {
		t.Fatalf("ReopenWriteUnder must never serialize to JSON, got %s", raw)
	}

	var decoded FilesystemPolicy

	payload := []byte(`{"ReopenWriteUnder":["/tmp/x"],"reopen_write_under":["/tmp/x"]}`)
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("json.Unmarshal FilesystemPolicy: %v", err)
	}

	if len(decoded.ReopenWriteUnder) != 0 {
		t.Fatalf("ReopenWriteUnder must never unmarshal from JSON, got %+v", decoded.ReopenWriteUnder)
	}
}

func TestFSCapabilityAndConfinement(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()

	sbx, err := New(Config{
		WorkDir: workDir,
	})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}
	defer checkClose(t, sbx)

	fsys := sbx.FS()

	// WriteFile & ReadFile
	if err := fsys.MkdirAll(ctx, "sub/nested", 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	if err := fsys.WriteFile(ctx, "sub/nested/hello.txt", []byte("world"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	data, err := fsys.ReadFile(ctx, "sub/nested/hello.txt")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	if string(data) != "world" {
		t.Fatalf("expected %q, got %q", "world", string(data))
	}

	// Standard io/fs.FS compatibility (fs.ReadFile)
	stdData, err := fs.ReadFile(fsys, "sub/nested/hello.txt")
	if err != nil {
		t.Fatalf("fs.ReadFile: %v", err)
	}

	if string(stdData) != "world" {
		t.Fatalf("expected %q, got %q", "world", string(stdData))
	}

	// ReadDir on ".", "", and subdirectory
	for _, rootPath := range []string{".", ""} {
		entries, err := fsys.ReadDir(ctx, rootPath)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", rootPath, err)
		}

		if len(entries) != 1 || entries[0].Name() != "sub" {
			t.Fatalf("unexpected ReadDir(%q) entries: %+v", rootPath, entries)
		}
	}

	// Stat, Lstat, Chmod, Rename, Remove, RemoveAll
	info, err := fsys.Stat(ctx, "sub/nested/hello.txt")
	if err != nil || info.Size() != 5 {
		t.Fatalf("Stat failed: info=%+v, err=%v", info, err)
	}

	if _, err := fsys.Lstat(ctx, "sub/nested/hello.txt"); err != nil {
		t.Fatalf("Lstat failed: %v", err)
	}

	if err := fsys.Chmod(ctx, "sub/nested/hello.txt", 0o600); err != nil {
		t.Fatalf("Chmod failed: %v", err)
	}

	if err := fsys.Rename(ctx, "sub/nested/hello.txt", "sub/nested/renamed.txt"); err != nil {
		t.Fatalf("Rename failed: %v", err)
	}

	if err := fsys.Remove(ctx, "sub/nested/renamed.txt"); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}

	if err := fsys.RemoveAll(ctx, "sub"); err != nil {
		t.Fatalf("RemoveAll failed: %v", err)
	}

	// Path escape checks: relative traversal, absolute outside path, and symlink escape
	outsideDir := t.TempDir()

	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	outsideAbs := "/etc/passwd"
	if runtime.GOOS == "windows" {
		outsideAbs = filepath.Join(filepath.VolumeName(workDir)+`\`, "Windows", "System32", "drivers", "etc", "hosts")
	}

	escapePaths := []string{
		"../secret.txt",
		"sub/../../secret.txt",
		outsideFile,
		outsideAbs,
	}
	for _, p := range escapePaths {
		if _, err := fsys.ResolvePath(p); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("ResolvePath(%q): expected ErrPathEscape, got %v", p, err)
		}
	}

	// Outside files can be accessed directly via fsys when outside workDir
	got, err := fsys.ReadFile(ctx, outsideFile)
	if err != nil {
		t.Fatalf("ReadFile(outsideFile): expected success, got %v", err)
	}

	if string(got) != "secret" {
		t.Fatalf("ReadFile(outsideFile): expected 'secret', got %q", string(got))
	}

	if err := fsys.WriteFile(ctx, outsideFile, []byte("updated"), 0o644); err != nil {
		t.Fatalf("WriteFile(outsideFile): expected success, got %v", err)
	}

	if gotUpdated, err := fsys.ReadFile(ctx, outsideFile); err != nil || string(gotUpdated) != "updated" {
		t.Fatalf("ReadFile(outsideFile) after write: got %q (err=%v)", string(gotUpdated), err)
	}

	// Symlink escape inside workDir pointing outside workDir
	symlinkPath := filepath.Join(workDir, "evil_link")
	if err := os.Symlink(outsideFile, symlinkPath); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatalf("create symlink: %v", err)
		}
	} else if _, err := fsys.ReadFile(ctx, "evil_link"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape on symlink escape, got %v", err)
	}

	// ResolvePath tests: relative, empty/dot, absolute inside WorkDir & realWorkDir, and escaping paths
	for _, rootIn := range []string{"", "."} {
		got, err := fsys.ResolvePath(rootIn)
		if err != nil || got != "." {
			t.Fatalf("ResolvePath(%q): expected \".\", got %q (err=%v)", rootIn, got, err)
		}
	}

	relInputs := []string{
		"./pkg/a.go",
		"pkg/sub/../a.go",
		filepath.Join(workDir, "pkg", "a.go"),
	}
	if realWorkDir, err := filepath.EvalSymlinks(workDir); err == nil && realWorkDir != workDir {
		relInputs = append(relInputs, filepath.Join(realWorkDir, "pkg", "a.go"))
	}

	wantRel := "pkg/a.go"

	for _, in := range relInputs {
		got, err := fsys.ResolvePath(in)
		if err != nil || got != wantRel {
			t.Fatalf("ResolvePath(%q): expected %q, got %q (err=%v)", in, wantRel, got, err)
		}
	}

	for _, esc := range []string{"../outside", "pkg/../../outside", outsideAbs, outsideFile} {
		if _, err := fsys.ResolvePath(esc); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("ResolvePath(%q): expected ErrPathEscape, got %v", esc, err)
		}
	}
}

func TestFSReadOnlyEnforcement(t *testing.T) {
	ctx := context.Background()

	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "existing.txt"), []byte("readonly-data"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	sbx, err := New(Config{
		WorkDir:  workDir,
		ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("New read-only sandbox: %v", err)
	}
	defer checkClose(t, sbx)

	fsys := sbx.FS()

	// Reads succeed
	data, err := fsys.ReadFile(ctx, "existing.txt")
	if err != nil || string(data) != "readonly-data" {
		t.Fatalf("ReadFile failed on read-only sandbox: %v", err)
	}

	// All mutating operations fail with ErrReadOnly
	if err := fsys.WriteFile(ctx, "new.txt", []byte("x"), 0o644); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on WriteFile, got %v", err)
	}

	if _, err := fsys.OpenFile(ctx, "existing.txt", os.O_WRONLY, 0o644); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on OpenFile(O_WRONLY), got %v", err)
	}

	if err := fsys.MkdirAll(ctx, "dir", 0o755); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on MkdirAll, got %v", err)
	}

	if err := fsys.Remove(ctx, "existing.txt"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on Remove, got %v", err)
	}

	if err := fsys.RemoveAll(ctx, "existing.txt"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on RemoveAll, got %v", err)
	}

	if err := fsys.Rename(ctx, "existing.txt", "renamed.txt"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on Rename, got %v", err)
	}

	if err := fsys.Chmod(ctx, "existing.txt", 0o600); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on Chmod, got %v", err)
	}

	// Opening read-only succeeds, but calling Write on the returned File returns ErrReadOnly
	f, err := fsys.OpenFile(ctx, "existing.txt", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("OpenFile(O_RDONLY) failed: %v", err)
	}
	defer checkClose(t, f)

	if _, err := f.Write([]byte("mutate")); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly when writing to read-only File handle, got %v", err)
	}
}

func TestRenameConfinesWorkspaceEndpoints(t *testing.T) {
	work, external := t.TempDir(), t.TempDir()

	s, err := New(Config{WorkDir: work})
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, s)

	if err := os.Symlink(external, filepath.Join(work, "link")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}
		t.Fatal(err)
	}

	for _, pair := range [][2]string{
		{"link/src", "dst"},
		{"link/src", filepath.Join(external, "dst")},
		{filepath.Join(external, "src"), "link/dst"},
	} {
		if err := s.FS().Rename(t.Context(), pair[0], pair[1]); !errors.Is(err, ErrPathEscape) {
			t.Errorf("Rename%v: got %v, want path escape", pair, err)
		}
	}
}

func TestFSOpenNoFollow(t *testing.T) {
	work, external := t.TempDir(), t.TempDir()

	s, err := New(Config{WorkDir: work})
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, s)

	if err := os.MkdirAll(filepath.Join(work, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}

	scriptPath := filepath.Join(work, "scripts", "run.sh")
	if err := os.WriteFile(scriptPath, []byte("echo ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(scriptPath, filepath.Join(work, "linked.sh")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}
		t.Fatal(err)
	}

	if err := os.Symlink(external, filepath.Join(work, "extdir")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}
		t.Fatal(err)
	}

	file, err := s.FS().OpenNoFollow(t.Context(), "scripts/run.sh")
	if err != nil {
		t.Fatalf("OpenNoFollow valid script: %v", err)
	}
	_ = file.Close()

	for _, bad := range []string{
		"linked.sh",
		"extdir/file",
		"extdir/../scripts/run.sh",
		"../outside.sh",
		filepath.Join(external, "file"),
	} {
		f, err := s.FS().OpenNoFollow(t.Context(), bad)
		if err == nil {
			_ = f.Close()
			t.Errorf("OpenNoFollow(%q) succeeded, want ErrPathEscape", bad)

			continue
		}

		if !errors.Is(err, ErrPathEscape) {
			t.Errorf("OpenNoFollow(%q) = %v, want ErrPathEscape", bad, err)
		}
	}

	if f, err := s.FS().OpenNoFollow(t.Context(), "scripts"); err == nil {
		_ = f.Close()
		t.Error("OpenNoFollow on directory succeeded, want error")
	}
}

func TestUploadAndDownload(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()
	hostSrcDir := t.TempDir()
	hostDstDir := t.TempDir()

	// Populate hostSrcDir with a file and a nested directory tree
	singleHostFile := filepath.Join(hostSrcDir, "single.txt")
	if err := os.WriteFile(singleHostFile, []byte("single-file-payload"), 0o640); err != nil {
		t.Fatalf("write singleHostFile: %v", err)
	}

	treeRoot := filepath.Join(hostSrcDir, "bundle")
	if err := os.MkdirAll(filepath.Join(treeRoot, "nested"), 0o755); err != nil {
		t.Fatalf("mkdir bundle: %v", err)
	}

	if err := os.WriteFile(filepath.Join(treeRoot, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}

	if err := os.WriteFile(filepath.Join(treeRoot, "nested", "b.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}

	sbx, err := New(Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}
	defer checkClose(t, sbx)

	// 1. Upload single file into sandbox
	if err := sbx.Upload(ctx, singleHostFile, "uploaded/single.txt"); err != nil {
		t.Fatalf("Upload single file: %v", err)
	}

	gotSingle, err := sbx.FS().ReadFile(ctx, "uploaded/single.txt")
	if err != nil || string(gotSingle) != "single-file-payload" {
		t.Fatalf("ReadFile uploaded single: got %q, err %v", string(gotSingle), err)
	}

	// 2. Upload directory tree into sandbox
	if err := sbx.Upload(ctx, treeRoot, "imported_bundle"); err != nil {
		t.Fatalf("Upload directory tree: %v", err)
	}

	gotBeta, err := sbx.FS().ReadFile(ctx, "imported_bundle/nested/b.txt")
	if err != nil || string(gotBeta) != "beta" {
		t.Fatalf("ReadFile uploaded tree file: got %q, err %v", string(gotBeta), err)
	}

	// 3. Download single file to host
	downloadedSingle := filepath.Join(hostDstDir, "out_single.txt")
	if err := sbx.Download(ctx, "uploaded/single.txt", downloadedSingle); err != nil {
		t.Fatalf("Download single file: %v", err)
	}

	hostSingleBytes, err := os.ReadFile(downloadedSingle)
	if err != nil || string(hostSingleBytes) != "single-file-payload" {
		t.Fatalf("verify downloaded single file: got %q, err %v", string(hostSingleBytes), err)
	}

	// 4. Download directory tree to host
	downloadedTree := filepath.Join(hostDstDir, "out_bundle")
	if err := sbx.Download(ctx, "imported_bundle", downloadedTree); err != nil {
		t.Fatalf("Download directory tree: %v", err)
	}

	hostBetaBytes, err := os.ReadFile(filepath.Join(downloadedTree, "nested", "b.txt"))
	if err != nil || string(hostBetaBytes) != "beta" {
		t.Fatalf("verify downloaded tree file: got %q, err %v", string(hostBetaBytes), err)
	}

	// 5. Reject path escapes on Upload and Download
	if err := sbx.Upload(ctx, singleHostFile, "../escape.txt"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape on Upload escape, got %v", err)
	}

	if err := sbx.Download(
		ctx,
		"../escape.txt",
		filepath.Join(hostDstDir, "nope.txt"),
	); !errors.Is(
		err,
		ErrPathEscape,
	) {
		t.Fatalf("expected ErrPathEscape on Download escape, got %v", err)
	}

	// 6. ReadOnly sandbox blocks Upload with ErrReadOnly, but allows Download
	roSbx, err := New(Config{
		WorkDir:  workDir,
		ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("New RO sandbox: %v", err)
	}
	defer checkClose(t, roSbx)

	if err := roSbx.Upload(ctx, singleHostFile, "blocked.txt"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on Upload to read-only sandbox, got %v", err)
	}

	roDownloadTarget := filepath.Join(hostDstDir, "ro_downloaded.txt")
	if err := roSbx.Download(ctx, "uploaded/single.txt", roDownloadTarget); err != nil {
		t.Fatalf("expected Download to succeed on read-only sandbox, got %v", err)
	}
}

func sbxHelperCommand(t *testing.T, action string) Command {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	return Command{
		Name: exe,
		Env:  map[string]string{sbxTestHelperEnv: action},
	}
}

func TestProcExecEnvIsolationAndConfinement(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()

	// Set a sensitive host daemon environment variable and verify it is NOT leaked.
	t.Setenv("TASKSMITH_HOST_SECRET_KEY", "super-secret-host-value")

	sbx, err := New(Config{
		WorkDir: workDir,
		Env: map[string]string{
			"SANDBOX_BASE_VAR": "from_config",
			"OVERRIDE_ME":      "initial",
		},
	})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}
	defer checkClose(t, sbx)

	cmd := sbxHelperCommand(t, "env-probe")
	cmd.Env["OVERRIDE_ME"] = "from_cmd"

	res, err := sbx.Proc().Exec(ctx, cmd)
	if err != nil {
		t.Fatalf("Proc.Exec failed: %v", err)
	}

	if res.ExitCode != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr: %s)", res.ExitCode, string(res.Stderr))
	}

	expectedPrefix := "HOST=|BASE=from_config|OVER=from_cmd|HOME="
	if !strings.HasPrefix(string(res.Stdout), expectedPrefix) {
		t.Fatalf("env isolation mismatch: expected prefix %q, got %q", expectedPrefix, string(res.Stdout))
	}

	procHome := strings.TrimPrefix(string(res.Stdout), expectedPrefix)
	if procHome == workDir || procHome == "" {
		t.Fatalf("expected HOME to not be workDir (%q), got %q", workDir, procHome)
	}

	// Verify non-zero exit code is captured cleanly without returning a Go error
	stderrCmd := sbxHelperCommand(t, "stderr-exit")
	stderrCmd.Stdin = strings.NewReader("error-input")

	resNonZero, err := sbx.Proc().Exec(ctx, stderrCmd)
	if err != nil {
		t.Fatalf("expected nil Go error on non-zero exit code, got %v", err)
	}

	if resNonZero.ExitCode != 42 || string(resNonZero.Stderr) != "error-input" {
		t.Fatalf("unexpected non-zero result: code=%d stderr=%q", resNonZero.ExitCode, string(resNonZero.Stderr))
	}

	// Verify Command.Dir confinement
	pwdCmd := sbxHelperCommand(t, "pwd")
	pwdCmd.Dir = "../outside"

	if _, err := sbx.Proc().Exec(ctx, pwdCmd); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape for escaping Command.Dir, got %v", err)
	}

	// Verify timeout kills process group
	sleepCmd := sbxHelperCommand(t, "sleep")
	sleepCmd.Timeout = 100 * time.Millisecond

	_, err = sbx.Proc().Exec(ctx, sleepCmd)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func TestProcUnsandboxedReadOnlyGuards(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()

	sbx, err := New(Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}
	defer func() { _ = sbx.Close() }()

	// A per-command read-only flag combined with unsandboxed execution is
	// rejected: bypassing the kernel wrapper would silently drop the
	// read-only enforcement the command promised.
	roCmd := sbxHelperCommand(t, "true")
	roCmd.Unsandboxed = true
	roCmd.ReadOnly = true

	if _, err := sbx.Proc().Exec(ctx, roCmd); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly for unsandboxed read-only command, got %v", err)
	}

	// A session-wide read-only posture rejects unsandboxed commands too.
	sbx.SetReadOnly(true)

	unsandboxedCmd := sbxHelperCommand(t, "true")
	unsandboxedCmd.Unsandboxed = true

	if _, err := sbx.Proc().Exec(ctx, unsandboxedCmd); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly for unsandboxed command in read-only session, got %v", err)
	}

	// Sandboxed commands still work under read-only (read-only enforcement
	// itself is unchanged).
	res, err := sbx.Proc().Exec(ctx, sbxHelperCommand(t, "true"))
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("expected sandboxed command to still run, got %v (%+v)", err, res)
	}
	sbx.SetReadOnly(false)

	// With the guards lifted, an unsandboxed command runs to completion (in
	// local mode the flag is a no-op, so this proves the guard does not
	// reject valid unsandboxed execution).
	if _, err := sbx.Proc().Exec(ctx, unsandboxedCmd); err != nil {
		t.Fatalf("expected unsandboxed command to run once guards lifted, got %v", err)
	}
}

func TestProcStartStreamingAndCloseCleanup(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()

	sbx, err := New(Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}

	// Start interactive streaming process
	proc, err := sbx.Proc().Start(ctx, sbxHelperCommand(t, "ack-stdin"))
	if err != nil {
		t.Fatalf("Proc.Start: %v", err)
	}

	if proc.PID() <= 0 {
		t.Fatalf("expected positive PID, got %d", proc.PID())
	}

	if _, err := io.WriteString(proc.Stdin(), "ping\n"); err != nil {
		t.Fatalf("write stdin: %v", err)
	}

	buf := make([]byte, 64)

	n, err := proc.Stdout().Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("read stdout: %v", err)
	}

	if !bytes.Contains(buf[:n], []byte("ack:ping")) {
		t.Fatalf("expected stdout to contain ack:ping, got %q", string(buf[:n]))
	}

	pid := proc.PID()

	// Closing the sandbox must kill the active process group
	if err := sbx.Close(); err != nil {
		t.Fatalf("sbx.Close(): %v", err)
	}

	_, _ = proc.Wait()

	// Verify process is no longer alive
	if sys.IsPIDAlive(pid) {
		t.Fatalf("expected process %d to be terminated after Sandbox.Close()", pid)
	}

	// Subsequent operations on closed sandbox return ErrSandboxClosed
	if _, err := sbx.FS().ReadFile(ctx, "any.txt"); !errors.Is(err, ErrSandboxClosed) {
		t.Fatalf("expected ErrSandboxClosed on FS, got %v", err)
	}

	if _, err := sbx.Proc().Exec(ctx, sbxHelperCommand(t, "true")); !errors.Is(err, ErrSandboxClosed) {
		t.Fatalf("expected ErrSandboxClosed on Proc, got %v", err)
	}

	if _, err := sbx.Net().DialContext(ctx, "tcp", "example.com:80"); !errors.Is(err, ErrSandboxClosed) {
		t.Fatalf("expected ErrSandboxClosed on Net, got %v", err)
	}
}

func TestConcurrentNetworkPolicy(t *testing.T) {
	policy := NetworkPolicy{AllowedHosts: []string{"allowed.test"}, BlockedHosts: []string{"blocked.test"}}

	sbx, err := New(Config{WorkDir: t.TempDir(), Network: policy})
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, sbx)

	policy.AllowedHosts[0] = "blocked.test"
	policy.BlockedHosts[0] = "allowed.test"

	if _, err := sbx.Net().ValidateURL("https://allowed.test"); err != nil {
		t.Fatalf("constructor retained caller slices: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)

		for range 256 {
			policy := NetworkPolicy{BlockedHosts: []string{"blocked.test"}}
			if err := sbx.SetNetworkPolicy(policy); err != nil {
				t.Error(err)
				return
			}
			policy.BlockedHosts[0] = "changed.test"
		}
	}()

	for range 256 {
		if _, err := sbx.Net().ValidateURL("https://blocked.test"); !errors.Is(err, ErrHostBlocked) {
			t.Errorf("ValidateURL: expected blocked host, got %v", err)
			break
		}

		conn, err := sbx.Net().DialContext(t.Context(), "tcp", "blocked.test:443")
		if conn != nil {
			_ = conn.Close()
		}

		if !errors.Is(err, ErrHostBlocked) {
			t.Errorf("DialContext: expected blocked host, got %v", err)
			break
		}
	}
	<-done
}

func TestNetPolicyEnforcement(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()

	// 1. Network Disabled
	sbxDisabled, err := New(Config{
		WorkDir: workDir,
		Network: NetworkPolicy{Disabled: true},
	})
	if err != nil {
		t.Fatalf("New disabled-net sandbox: %v", err)
	}
	defer checkClose(t, sbxDisabled)

	if _, err := sbxDisabled.Net().DialContext(ctx, "tcp", "example.com:80"); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("expected ErrNetworkDisabled, got %v", err)
	}

	// 2. AllowLoopback false by default
	sbxNoLoop, err := New(Config{
		WorkDir: workDir,
		Network: NetworkPolicy{AllowLoopback: false},
	})
	if err != nil {
		t.Fatalf("New no-loopback sandbox: %v", err)
	}
	defer checkClose(t, sbxNoLoop)

	for _, addr := range []string{"127.0.0.1:8080", "[::1]:8080", "localhost:8080"} {
		if _, err := sbxNoLoop.Net().DialContext(ctx, "tcp", addr); !errors.Is(err, ErrLoopbackBlocked) {
			t.Fatalf("DialContext(%q): expected ErrLoopbackBlocked, got %v", addr, err)
		}
	}

	// 3. AllowedHosts and BlockedHosts (including wildcard matching) + AllowLoopback HTTPClient test
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("sandbox-net-ok"))
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse httptest url: %v", err)
	}
	srvHost := parsedURL.Hostname()

	sbxPolicy, err := New(Config{
		WorkDir: workDir,
		Network: NetworkPolicy{
			AllowedHosts:  []string{srvHost, "*.trusted.example.com"},
			BlockedHosts:  []string{"blocked.trusted.example.com", "*.evil.org"},
			AllowLoopback: true,
		},
	})
	if err != nil {
		t.Fatalf("New policy sandbox: %v", err)
	}
	defer checkClose(t, sbxPolicy)

	// Blocked exact host inside allowed wildcard must be rejected (BlockedHosts takes precedence)
	if _, err := sbxPolicy.Net().
		DialContext(ctx, "tcp", "blocked.trusted.example.com:443"); !errors.Is(
		err,
		ErrHostBlocked,
	) {
		t.Fatalf("expected ErrHostBlocked for blocked subdomain, got %v", err)
	}
	// Blocked wildcard host
	if _, err := sbxPolicy.Net().DialContext(ctx, "tcp", "sub.evil.org:443"); !errors.Is(err, ErrHostBlocked) {
		t.Fatalf("expected ErrHostBlocked for *.evil.org, got %v", err)
	}
	// Unlisted host when AllowedHosts is non-empty
	if _, err := sbxPolicy.Net().DialContext(ctx, "tcp", "unlisted.example.org:443"); !errors.Is(err, ErrHostBlocked) {
		t.Fatalf("expected ErrHostBlocked for unlisted host, got %v", err)
	}

	// Allowed loopback httptest server works via HTTPClient()
	resp, err := sbxPolicy.Net().HTTPClient().Get(srv.URL)
	if err != nil {
		t.Fatalf("HTTPClient.Get(%q) failed: %v", srv.URL, err)
	}
	defer checkClose(t, resp.Body)

	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "sandbox-net-ok" {
		t.Fatalf("unexpected response body %q (err=%v)", string(body), err)
	}

	// 4. ValidateURL checks
	if _, err := sbxDisabled.Net().ValidateURL("https://example.com/path"); !errors.Is(err, ErrNetworkDisabled) {
		t.Fatalf("expected ErrNetworkDisabled from ValidateURL, got %v", err)
	}

	invalidURLs := []string{
		"",
		"   ",
		"://bad-url",
		"ftp://example.com/file",
		"file:relative-path",
		"http:///no-host",
	}
	for _, raw := range invalidURLs {
		if _, err := sbxNoLoop.Net().ValidateURL(raw); !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("ValidateURL(%q): expected ErrInvalidURL, got %v", raw, err)
		}
	}

	for _, loopURL := range []string{
		"http://127.0.0.1:8080/test",
		"http://[::1]:8080/test",
		"https://localhost/api",
		"https://sub.localhost/api",
		"http://0.0.0.0:8080/",
	} {
		if _, err := sbxNoLoop.Net().ValidateURL(loopURL); !errors.Is(err, ErrLoopbackBlocked) {
			t.Fatalf("ValidateURL(%q): expected ErrLoopbackBlocked, got %v", loopURL, err)
		}
	}

	if _, err := sbxPolicy.Net().
		ValidateURL("https://blocked.trusted.example.com/v1"); !errors.Is(
		err,
		ErrHostBlocked,
	) {
		t.Fatalf("expected ErrHostBlocked for blocked subdomain URL, got %v", err)
	}

	if _, err := sbxPolicy.Net().ValidateURL("https://sub.evil.org/v1"); !errors.Is(err, ErrHostBlocked) {
		t.Fatalf("expected ErrHostBlocked for blocked wildcard URL, got %v", err)
	}

	if _, err := sbxPolicy.Net().ValidateURL("https://unlisted.example.org/v1"); !errors.Is(err, ErrHostBlocked) {
		t.Fatalf("expected ErrHostBlocked for unlisted host URL, got %v", err)
	}

	u, err := sbxPolicy.Net().ValidateURL("https://api.trusted.example.com/v1/chat?x=1")
	if err != nil || u.Hostname() != "api.trusted.example.com" {
		t.Fatalf("expected valid URL for allowed wildcard host, got u=%v err=%v", u, err)
	}

	if _, err := sbxPolicy.Net().ValidateURL(srv.URL + "/health"); err != nil {
		t.Fatalf("expected valid URL for loopback server when AllowLoopback=true, got %v", err)
	}

	// Closed sandbox returns ErrSandboxClosed on ValidateURL
	_ = sbxPolicy.Close()
	if _, err := sbxPolicy.Net().ValidateURL("https://api.trusted.example.com"); !errors.Is(err, ErrSandboxClosed) {
		t.Fatalf("expected ErrSandboxClosed on closed sandbox ValidateURL, got %v", err)
	}
}

func TestSandboxSetEnv(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()

	initial := map[string]string{
		"PATH":    os.Getenv("PATH"),
		"INITIAL": "alpha",
		"DROP_ME": "present",
	}

	sbx, err := New(Config{
		WorkDir: workDir,
		Env:     initial,
	})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}

	defer func() { _ = sbx.Close() }()

	updated := map[string]string{
		"PATH":    os.Getenv("PATH"),
		"INITIAL": "beta",
		"ADDED":   "gamma",
	}
	sbx.SetEnv(updated)
	updated["MUTATED"] = "ignored"

	gotEnv := sbx.Env()
	if gotEnv["INITIAL"] != "beta" || gotEnv["ADDED"] != "gamma" {
		t.Fatalf("SetEnv did not update Env(): %v", gotEnv)
	}

	if _, ok := gotEnv["DROP_ME"]; ok {
		t.Fatalf("SetEnv kept stale key DROP_ME: %v", gotEnv)
	}

	if _, ok := gotEnv["MUTATED"]; ok {
		t.Fatalf("SetEnv did not clone caller map: %v", gotEnv)
	}

	res, err := sbx.Proc().Exec(ctx, sbxHelperCommand(t, "env-set-probe"))
	if err != nil {
		t.Fatalf("Proc.Exec: %v", err)
	}

	if got := strings.TrimSpace(string(res.Stdout)); got != "beta|gamma|missing" {
		t.Fatalf("Proc.Exec stdout = %q, want %q", got, "beta|gamma|missing")
	}
}

func TestSandboxFilesystemPolicyAccessors(t *testing.T) {
	workDir := t.TempDir()

	sbx, err := New(Config{
		WorkDir: workDir,
		Filesystem: FilesystemPolicy{
			DeniedReadPaths: []string{"/tmp/fake-home/u/.ssh"},
			ExtraWritePaths: []string{"/tmp/extra"},
		},
	})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}

	defer func() { _ = sbx.Close() }()

	got := sbx.Filesystem()
	if len(got.DeniedReadPaths) != 1 || len(got.ExtraWritePaths) != 1 || len(got.DeniedWritePaths) != 0 {
		t.Fatalf("Filesystem() did not reflect config: %+v", got)
	}

	got.DeniedReadPaths[0] = "mutated"
	if again := sbx.Filesystem(); again.DeniedReadPaths[0] == "mutated" {
		t.Fatalf("Filesystem() must return a defensive copy")
	}

	policy := FilesystemPolicy{
		DeniedWritePaths: []string{filepath.Join(workDir, ".agents"), "  "},
		AllowReadPaths:   []string{"/tmp/fake-home/u/.ssh/keys"},
		ReopenWriteUnder: []string{"/tmp/xdg/tasksmith", "  "},
	}
	sbx.SetFilesystemPolicy(policy)
	policy.DeniedWritePaths[0] = "mutated"
	policy.ReopenWriteUnder[0] = "mutated"

	updated := sbx.Filesystem()
	if len(updated.DeniedWritePaths) != 1 || updated.DeniedWritePaths[0] == "mutated" {
		t.Fatalf("SetFilesystemPolicy must clone and drop blank entries: %+v", updated)
	}

	if len(updated.DeniedReadPaths) != 0 || len(updated.ExtraWritePaths) != 0 {
		t.Fatalf("SetFilesystemPolicy must replace the whole policy: %+v", updated)
	}

	if len(updated.AllowReadPaths) != 1 {
		t.Fatalf("SetFilesystemPolicy lost AllowReadPaths: %+v", updated)
	}

	if len(updated.ReopenWriteUnder) != 1 || updated.ReopenWriteUnder[0] == "mutated" {
		t.Fatalf("SetFilesystemPolicy must clone and drop blank ReopenWriteUnder entries: %+v", updated)
	}
}

func TestSandboxSetReadOnly(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()

	sbx, err := New(Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}
	defer func() { _ = sbx.Close() }()

	if sbx.ReadOnly() {
		t.Fatalf("fresh sandbox must be writable")
	}

	if err := sbx.FS().WriteFile(ctx, "before.txt", []byte("ok"), 0o644); err != nil {
		t.Fatalf("WriteFile on writable sandbox: %v", err)
	}

	sbx.SetReadOnly(true)

	if !sbx.ReadOnly() {
		t.Fatalf("SetReadOnly(true) not reflected by ReadOnly()")
	}

	if err := sbx.FS().WriteFile(ctx, "after.txt", []byte("nope"), 0o644); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("WriteFile after SetReadOnly(true) = %v, want ErrReadOnly", err)
	}

	if err := sbx.Upload(ctx, filepath.Join(workDir, "before.txt"), "copy.txt"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Upload after SetReadOnly(true) = %v, want ErrReadOnly", err)
	}

	sbx.SetReadOnly(false)

	if err := sbx.FS().WriteFile(ctx, "after.txt", []byte("ok again"), 0o644); err != nil {
		t.Fatalf("WriteFile after SetReadOnly(false): %v", err)
	}
}

func TestAvailabilityMatchesProbe(t *testing.T) {
	avail := Availability()

	if want := nativeBackendName(); avail.Backend != want {
		t.Errorf("backend = %q, want %q", avail.Backend, want)
	}

	if probeErr := NativeAvailable(); probeErr != nil {
		if avail.Available {
			t.Errorf("available = true while probe reports %v", probeErr)
		}

		if avail.Error == "" {
			t.Errorf("expected probe error detail when unavailable")
		}
	} else {
		if !avail.Available {
			t.Errorf("available = false while probe succeeded")
		}

		if avail.Error != "" || avail.Remediation != "" {
			t.Errorf("successful probe should carry no error/remediation, got %+v", avail)
		}
	}

	if second := Availability(); second != avail {
		t.Errorf("Availability must be cached: first=%+v second=%+v", avail, second)
	}
}

func TestReadOnlyAllowsSessionWriteDirs(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()
	plansDir := filepath.Join(t.TempDir(), "sessions", "s1", "plans")
	otherOutside := filepath.Join(t.TempDir(), "other.txt")

	sbx, err := New(Config{
		WorkDir:          workDir,
		Mode:             ModeLocal,
		ReadOnly:         true,
		SessionWriteDirs: []string{plansDir},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = sbx.Close() }()

	if err := sbx.FS().WriteFile(ctx, "repo.txt", []byte("nope"), 0o644); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("repo write in read-only sandbox = %v, want ErrReadOnly", err)
	}

	if err := sbx.FS().WriteFile(ctx, otherOutside, []byte("nope"), 0o644); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("outside write in read-only sandbox = %v, want ErrReadOnly", err)
	}

	if err := sbx.FS().MkdirAll(ctx, plansDir, 0o755); err != nil {
		t.Fatalf("MkdirAll plansDir: %v", err)
	}

	planFile := filepath.Join(plansDir, "plan.md")
	if err := sbx.FS().WriteFile(ctx, planFile, []byte("# Plan\n"), 0o644); err != nil {
		t.Fatalf("WriteFile in plansDir: %v", err)
	}

	data, err := sbx.FS().ReadFile(ctx, planFile)
	if err != nil || string(data) != "# Plan\n" {
		t.Fatalf("ReadFile in plansDir = %q, %v", data, err)
	}
}

func TestSessionReadDirsReadableButNotWritable(t *testing.T) {
	ctx := context.Background()
	workDir := t.TempDir()
	readDir := filepath.Join(t.TempDir(), "sessions", "parent", "scratchpad")

	if err := os.MkdirAll(readDir, 0o755); err != nil {
		t.Fatal(err)
	}

	srcFile := filepath.Join(readDir, "notes.md")
	if err := os.WriteFile(srcFile, []byte("parent notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, readOnly := range []bool{false, true} {
		mode := fmt.Sprintf("readOnly=%v", readOnly)
		t.Run(mode, func(t *testing.T) {
			sbx, err := New(Config{
				WorkDir:          workDir,
				Mode:             ModeLocal,
				ReadOnly:         readOnly,
				SessionReadDirs:  []string{readDir},
				SessionWriteDirs: []string{filepath.Join(t.TempDir(), "scratchpad")},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			defer func() { _ = sbx.Close() }()

			data, err := sbx.FS().ReadFile(ctx, srcFile)
			if err != nil || string(data) != "parent notes\n" {
				t.Fatalf("ReadFile in session read dir = %q, %v", data, err)
			}

			if _, err := sbx.FS().Stat(ctx, srcFile); err != nil {
				t.Fatalf("Stat in session read dir: %v", err)
			}

			if _, err := sbx.FS().OpenFile(ctx, srcFile, os.O_RDONLY, 0o644); err != nil {
				t.Fatalf("OpenFile read in session read dir: %v", err)
			}

			if err := sbx.FS().WriteFile(ctx, srcFile, []byte("clobber"), 0o644); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("WriteFile in session read dir = %v, want ErrPathEscape", err)
			}

			if _, err := sbx.FS().OpenFile(ctx, srcFile, os.O_WRONLY, 0o644); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("OpenFile write in session read dir = %v, want ErrPathEscape", err)
			}

			if err := sbx.FS().Remove(ctx, srcFile); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("Remove in session read dir = %v, want ErrPathEscape", err)
			}
		})
	}
}

func checkClose(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Errorf("close %T: %v", closer, err)
	}
}

func TestRemoveTempDir(t *testing.T) {
	for _, mode := range []os.FileMode{0o700, 0o500} {
		t.Run(mode.String(), func(t *testing.T) {
			dir := t.TempDir()

			nested := filepath.Join(dir, "cache")
			if err := os.Mkdir(nested, 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(filepath.Join(nested, "entry"), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			if err := os.Chmod(nested, mode); err != nil {
				t.Fatal(err)
			}

			if err := removeTempDirTree(dir); err != nil {
				t.Fatal(err)
			}
			requireRemoved(t, dir)
		})
	}
}

func requireRemoved(t *testing.T, dir string) {
	t.Helper()

	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat %q: %v, want not found", dir, err)
	}
}

func TestReclaimNativeTemp(t *testing.T) {
	if err := NativeAvailable(); err != nil {
		t.Skipf("native backend unavailable: %v", err)
	}

	for _, tc := range []struct {
		name   string
		policy NetworkPolicy
	}{
		{"disabled", NetworkPolicy{Disabled: true}},
		{"allowlist", NetworkPolicy{Allowlist: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testReclaimNativeTemp(t, tc.policy)
		})
	}
}

func testReclaimNativeTemp(t *testing.T, policy NetworkPolicy) {
	t.Helper()

	tmp := filepath.Dir(testutil.ShortSocketPath(t, "unused"))
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	scope := NewTempScope()
	t.Cleanup(func() {
		if err := scope.Cleanup(); err != nil {
			t.Error(err)
		}
	})

	cfg := Config{
		WorkDir: t.TempDir(),
		Mode:    ModeNative,
		Network: policy,
	}

	sb, err := scope.New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if err := sb.Close(); err != nil {
			t.Error(err)
		}
	}()

	matches, err := filepath.Glob(filepath.Join(tmp, "ts-sbx-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("unused sandbox allocated temp dir: %v, %v", matches, err)
	}
	run := func(sb Sandbox) string {
		res, err := sb.Proc().Exec(t.Context(), sbxHelperCommand(t, "print-tmpdir"))
		if err != nil {
			t.Fatal(err)
		}

		if res.ExitCode != 0 {
			t.Fatalf("native command failed: %s", res.Stderr)
		}

		return filepath.Dir(string(res.Stdout))
	}
	first := run(sb)

	p, err := sb.Proc().Start(t.Context(), sbxHelperCommand(t, "cat-eof"))
	if err != nil {
		t.Fatal(err)
	}

	if err := sb.ReleaseIdle(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(first); err != nil {
		t.Fatalf("active sandbox lost temp directory: %v", err)
	}

	if err := p.Stdin().Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}

	if err := sb.ReleaseIdle(); err != nil {
		t.Fatal(err)
	}

	requireRemoved(t, first)

	next := run(sb)
	if next == first {
		t.Fatalf("reused reclaimed directory: %s", next)
	}

	other, err := scope.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, other)

	deferred := run(other)

	root := filepath.Dir(deferred)
	if root != filepath.Dir(next) || filepath.Dir(root) != tmp {
		t.Fatalf("directories %q and %q do not share a scope in %q", next, deferred, tmp)
	}

	checkClose(t, sb)
	requireRemoved(t, next)
	scope.DeferRemoval()
	checkClose(t, other)

	if _, err := os.Stat(deferred); err != nil {
		t.Fatalf("deferred directory: %v", err)
	}

	for range 2 {
		if err := scope.Cleanup(); err != nil {
			t.Fatal(err)
		}
		requireRemoved(t, root)
	}
}
