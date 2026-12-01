package sandbox_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
)

func TestModeNativeExecution(t *testing.T) {
	if err := sandbox.NativeAvailable(); err != nil {
		t.Skipf("skipping live ModeNative test: %v", err)
	}

	ctx := context.Background()
	workDir := t.TempDir()
	outsideDir := t.TempDir()

	sbxRW, err := sandbox.New(sandbox.Config{
		Mode:    sandbox.ModeNative,
		WorkDir: workDir,
	})
	if err != nil {
		t.Fatalf("New ModeNative RW sandbox: %v", err)
	}
	defer checkClose(t, sbxRW)

	// Writing inside WorkDir must succeed
	resInside, err := sbxRW.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo allowed > inside.txt"},
	})
	if err != nil || resInside.ExitCode != 0 {
		t.Fatalf(
			"ModeNative write inside WorkDir failed: err=%v exit=%d stderr=%s",
			err,
			resInside.ExitCode,
			string(resInside.Stderr),
		)
	}

	// Verify child process can write to $HOME, which resolves inside tempDir (not workDir or host HOME)
	resHome, err := sbxRW.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", `echo "$HOME" > home_path.txt && echo "home-ok" > "$HOME/test_home.txt"`},
	})
	if err != nil || resHome.ExitCode != 0 {
		t.Fatalf(
			"ModeNative write inside $HOME failed: err=%v exit=%d stderr=%s",
			err,
			resHome.ExitCode,
			string(resHome.Stderr),
		)
	}

	homePathBytes, err := sbxRW.FS().ReadFile(ctx, "home_path.txt")
	if err != nil {
		t.Fatalf("ReadFile home_path.txt: %v", err)
	}
	sbxHome := strings.TrimSpace(string(homePathBytes))

	hostHome, _ := os.UserHomeDir()
	if sbxHome == "" || sbxHome == workDir || (hostHome != "" && sbxHome == hostHome) {
		t.Fatalf(
			"expected ModeNative $HOME to be isolated in tempDir, got %q (workDir=%q, hostHome=%q)",
			sbxHome,
			workDir,
			hostHome,
		)
	}

	// Writing outside WorkDir must be blocked by the kernel sandbox
	outsideTarget := filepath.Join(outsideDir, "escaped.txt")

	resOutside, err := sbxRW.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo forbidden > " + outsideTarget},
	})
	if err != nil {
		t.Fatalf("ModeNative Exec error: %v", err)
	}

	if resOutside.ExitCode == 0 {
		t.Fatalf("expected ModeNative kernel sandbox to block write outside WorkDir (%s)", outsideTarget)
	}

	if _, statErr := os.Stat(outsideTarget); !os.IsNotExist(statErr) {
		t.Fatalf("expected %s not to exist, got statErr=%v", outsideTarget, statErr)
	}

	// ModeNative with ReadOnly: true must block child processes from writing inside WorkDir
	sbxRO, err := sandbox.New(sandbox.Config{
		Mode:     sandbox.ModeNative,
		WorkDir:  workDir,
		ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("New ModeNative RO sandbox: %v", err)
	}
	defer checkClose(t, sbxRO)

	resRO, err := sbxRO.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo should_fail > ro_attempt.txt"},
	})
	if err != nil {
		t.Fatalf("ModeNative RO Exec error: %v", err)
	}

	if resRO.ExitCode == 0 {
		t.Fatalf("expected ModeNative ReadOnly sandbox to block file write inside WorkDir")
	}
}

func TestModeNativePerCommandReadOnly(t *testing.T) {
	if err := sandbox.NativeAvailable(); err != nil {
		t.Skipf("skipping live ModeNative test: %v", err)
	}

	ctx := context.Background()
	workDir := t.TempDir()

	sbx, err := sandbox.New(sandbox.Config{Mode: sandbox.ModeNative, WorkDir: workDir})
	if err != nil {
		t.Fatalf("New ModeNative sandbox: %v", err)
	}
	defer func() { _ = sbx.Close() }()

	// The sandbox itself is writable: a normal command may write inside WorkDir.
	resWritable, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo allowed > writable.txt"},
	})
	if err != nil || resWritable.ExitCode != 0 {
		t.Fatalf(
			"writable command failed: err=%v exit=%d stderr=%s",
			err,
			resWritable.ExitCode,
			string(resWritable.Stderr),
		)
	}

	// A per-command read-only request must block writes inside WorkDir even
	// though the sandbox itself is writable.
	resRO, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name:     "sh",
		Args:     []string{"-c", "echo forbidden > readonly_attempt.txt"},
		ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("per-command read-only Exec: %v", err)
	}

	if resRO.ExitCode == 0 {
		t.Fatalf("expected per-command ReadOnly to block write inside WorkDir")
	}

	if _, statErr := os.Stat(filepath.Join(workDir, "readonly_attempt.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("per-command ReadOnly write leaked to disk: statErr=%v", statErr)
	}

	// SetReadOnly on a live native sandbox affects subsequent executions.
	sbx.SetReadOnly(true)

	resLive, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo forbidden > live_ro_attempt.txt"},
	})
	if err != nil {
		t.Fatalf("Exec after SetReadOnly: %v", err)
	}

	if resLive.ExitCode == 0 {
		t.Fatalf("expected SetReadOnly(true) to block writes for subsequent native commands")
	}
}

func TestModeNativeDeniesCredentialPaths(t *testing.T) {
	if err := sandbox.NativeAvailable(); err != nil {
		t.Skipf("skipping live ModeNative test: %v", err)
	}

	ctx := context.Background()
	workDir := t.TempDir()
	home := t.TempDir()

	secretDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}

	secretFile := filepath.Join(secretDir, "id_ed25519")
	if err := os.WriteFile(secretFile, []byte("PRIVATE KEY MATERIAL"), 0o600); err != nil {
		t.Fatal(err)
	}

	visible := filepath.Join(workDir, "visible.txt")
	if err := os.WriteFile(visible, []byte("workspace data"), 0o644); err != nil {
		t.Fatal(err)
	}

	sbx, err := sandbox.New(sandbox.Config{
		Mode:    sandbox.ModeNative,
		WorkDir: workDir,
		Filesystem: sandbox.FilesystemPolicy{
			DeniedReadPaths: []string{secretDir},
		},
	})
	if err != nil {
		t.Fatalf("New ModeNative sandbox with denied paths: %v", err)
	}
	defer func() { _ = sbx.Close() }()

	resDenied, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "cat " + secretFile},
	})
	if err != nil {
		t.Fatalf("Exec denied read: %v", err)
	}

	if resDenied.ExitCode == 0 || strings.Contains(string(resDenied.Stdout), "PRIVATE KEY MATERIAL") {
		t.Fatalf(
			"expected denied credential read to fail, exit=%d stdout=%q",
			resDenied.ExitCode,
			string(resDenied.Stdout),
		)
	}

	resVisible, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "cat " + visible},
	})
	if err != nil || resVisible.ExitCode != 0 || string(resVisible.Stdout) != "workspace data" {
		t.Fatalf(
			"workspace read must stay allowed: err=%v exit=%d stdout=%q",
			err,
			resVisible.ExitCode,
			string(resVisible.Stdout),
		)
	}
}

// nativeGitEnv carries deterministic identity, config isolation, and signing
// opt-out so kernel sandboxed git commands never depend on the host user's
// configuration or GPG keychain.
var nativeGitEnv = map[string]string{
	"GIT_CONFIG_NOSYSTEM": "1",
	"GIT_CONFIG_GLOBAL":   "/dev/null",
	"GIT_TERMINAL_PROMPT": "0",
	"GIT_CONFIG_COUNT":    "4",
	"GIT_CONFIG_KEY_0":    "user.name",
	"GIT_CONFIG_VALUE_0":  "TaskSmith Test",
	"GIT_CONFIG_KEY_1":    "user.email",
	"GIT_CONFIG_VALUE_1":  "test@tasksmith.local",
	"GIT_CONFIG_KEY_2":    "commit.gpgsign",
	"GIT_CONFIG_VALUE_2":  "false",
	"GIT_CONFIG_KEY_3":    "tag.gpgsign",
	"GIT_CONFIG_VALUE_3":  "false",
}

// nativeGitEnvSlice renders nativeGitEnv for direct exec.Command usage.
var nativeGitEnvSlice = func() []string {
	out := make([]string, 0, len(nativeGitEnv))
	for k, v := range nativeGitEnv {
		out = append(out, k+"="+v)
	}

	return out
}()

func runHostGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not available: %v", err)
	}
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", cmdArgs...)

	cmd.Env = append(os.Environ(), nativeGitEnvSlice...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("host git %v: %v: %s", args, err, out)
	}
}

func TestModeNativeProtectedWritePathsAndExtraWrite(t *testing.T) {
	if err := sandbox.NativeAvailable(); err != nil {
		t.Skipf("skipping live ModeNative test: %v", err)
	}

	ctx := context.Background()
	workDir := t.TempDir()
	extraDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(workDir, ".agents", "rules"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(workDir, "WORKSPACE.md"), []byte("# Workspace\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(workDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}

	sbx, err := sandbox.New(sandbox.Config{
		Mode:    sandbox.ModeNative,
		WorkDir: workDir,
		Filesystem: sandbox.FilesystemPolicy{
			ExtraWritePaths: []string{extraDir},
			DeniedWritePaths: []string{
				filepath.Join(workDir, ".agents"),
				filepath.Join(workDir, "WORKSPACE.md"),
				filepath.Join(workDir, ".git", "hooks"),
			},
		},
	})
	if err != nil {
		t.Fatalf("New ModeNative sandbox with protected paths: %v", err)
	}
	defer func() { _ = sbx.Close() }()

	// Normal workspace writes stay allowed.
	resNormal, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo ok > normal.txt"},
	})
	if err != nil || resNormal.ExitCode != 0 {
		t.Fatalf("normal workspace write failed: err=%v exit=%d stderr=%s", err, resNormal.ExitCode, resNormal.Stderr)
	}

	// Writes into ExtraWritePaths outside WorkDir must succeed.
	extraTarget := filepath.Join(extraDir, "artifact.txt")

	resExtra, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo artifact > " + extraTarget},
	})
	if err != nil || resExtra.ExitCode != 0 {
		t.Fatalf("extra write path write failed: err=%v exit=%d stderr=%s", err, resExtra.ExitCode, resExtra.Stderr)
	}

	if data, readErr := os.ReadFile(extraTarget); readErr != nil || strings.TrimSpace(string(data)) != "artifact" {
		t.Fatalf("extra write path content missing: err=%v data=%q", readErr, data)
	}

	// Protected paths inside WorkDir must stay read-only at the kernel level.
	for name, script := range map[string]string{
		".agents":      "echo pwned > .agents/rules/evil.rule.md",
		"WORKSPACE.md": "echo pwned > WORKSPACE.md",
		".git/hooks":   "echo pwned > .git/hooks/pre-commit",
	} {
		res, execErr := sbx.Proc().Exec(ctx, sandbox.Command{
			Name: "sh",
			Args: []string{"-c", script},
		})
		if execErr != nil {
			t.Fatalf("Exec protected write %s: %v", name, execErr)
		}

		if res.ExitCode == 0 {
			t.Fatalf("expected kernel-protected %s write to be blocked, stderr=%s", name, res.Stderr)
		}
	}

	// Live policy update: a newly granted ExtraWritePath takes effect on the
	// very next command without recreating the sandbox.
	secondExtra := t.TempDir()
	sbx.SetFilesystemPolicy(sandbox.FilesystemPolicy{
		ExtraWritePaths: []string{extraDir, secondExtra},
		DeniedWritePaths: []string{
			filepath.Join(workDir, ".agents"),
			filepath.Join(workDir, "WORKSPACE.md"),
			filepath.Join(workDir, ".git", "hooks"),
		},
	})
	secondTarget := filepath.Join(secondExtra, "live.txt")

	resLive, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo live > " + secondTarget},
	})
	if err != nil || resLive.ExitCode != 0 {
		t.Fatalf(
			"SetFilesystemPolicy must widen writes for subsequent commands: err=%v exit=%d stderr=%s",
			err,
			resLive.ExitCode,
			resLive.Stderr,
		)
	}
}

func TestModeNativeLinkedGitWorktreeCommit(t *testing.T) {
	if err := sandbox.NativeAvailable(); err != nil {
		t.Skipf("skipping live ModeNative test: %v", err)
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not available: %v", err)
	}

	ctx := context.Background()
	repoDir := t.TempDir()
	runHostGit(t, repoDir, "init", "-b", "main")

	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runHostGit(t, repoDir, "add", "README.md")
	runHostGit(t, repoDir, "commit", "-m", "initial")

	wtDir := filepath.Join(t.TempDir(), "wt-agent")
	runHostGit(t, repoDir, "worktree", "add", "--detach", wtDir, "HEAD")

	commonGitDir := filepath.Join(repoDir, ".git")

	sbx, err := sandbox.New(sandbox.Config{
		Mode:    sandbox.ModeNative,
		WorkDir: wtDir,
		Env:     nativeGitEnv,
		Filesystem: sandbox.FilesystemPolicy{
			ExtraWritePaths:  []string{commonGitDir},
			DeniedWritePaths: []string{filepath.Join(commonGitDir, "hooks"), filepath.Join(commonGitDir, "config")},
		},
	})
	if err != nil {
		t.Fatalf("New ModeNative worktree sandbox: %v", err)
	}

	defer func() { _ = sbx.Close() }()

	if err := os.WriteFile(filepath.Join(wtDir, "feature.txt"), []byte("worktree feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	resAdd, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "git",
		Args: []string{"add", "feature.txt"},
	})
	if err != nil || resAdd.ExitCode != 0 {
		t.Fatalf("git add inside linked worktree failed: err=%v exit=%d stderr=%s", err, resAdd.ExitCode, resAdd.Stderr)
	}

	resCommit, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "git",
		Args: []string{"commit", "-m", "sandboxed worktree commit"},
	})
	if err != nil || resCommit.ExitCode != 0 {
		t.Fatalf(
			"git commit inside linked worktree failed: err=%v exit=%d stderr=%s",
			err,
			resCommit.ExitCode,
			resCommit.Stderr,
		)
	}

	resLog, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "git",
		Args: []string{"log", "--oneline"},
	})
	if err != nil || resLog.ExitCode != 0 || !strings.Contains(string(resLog.Stdout), "sandboxed worktree commit") {
		t.Fatalf("committed worktree history missing: err=%v exit=%d stdout=%s", err, resLog.ExitCode, resLog.Stdout)
	}

	// The shared repository config must stay tamper-proof even though the
	// common git dir is writable.
	resConfig, err := sbx.Proc().Exec(ctx, sandbox.Command{
		Name: "sh",
		Args: []string{"-c", "echo pwned > " + filepath.Join(commonGitDir, "config")},
	})
	if err != nil {
		t.Fatalf("Exec worktree config write: %v", err)
	}

	if resConfig.ExitCode == 0 {
		t.Fatalf("expected <main-repo>/.git/config write to be blocked, stderr=%s", resConfig.Stderr)
	}
}

func checkClose(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Errorf("close %T: %v", closer, err)
	}
}
