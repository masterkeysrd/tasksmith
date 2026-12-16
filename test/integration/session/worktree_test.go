package session_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

var testGitEnv = []string{
	"GIT_CONFIG_NOSYSTEM=1",
	"GIT_CONFIG_GLOBAL=" + os.DevNull,
	"GIT_TERMINAL_PROMPT=0",
	"GIT_CONFIG_COUNT=4",
	"GIT_CONFIG_KEY_0=user.name",
	"GIT_CONFIG_VALUE_0=TaskSmith Test",
	"GIT_CONFIG_KEY_1=user.email",
	"GIT_CONFIG_VALUE_1=test@tasksmith.local",
	"GIT_CONFIG_KEY_2=commit.gpgsign",
	"GIT_CONFIG_VALUE_2=false",
	"GIT_CONFIG_KEY_3=tag.gpgsign",
	"GIT_CONFIG_VALUE_3=false",
}

func runSessionTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not available: %v", err)
	}
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)

	cmd.Env = append(os.Environ(), testGitEnv...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestLinkedGitWorktreePaths(t *testing.T) {
	repoDir := t.TempDir()
	runSessionTestGit(t, repoDir, "init", "-b", "main")

	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSessionTestGit(t, repoDir, "add", "README.md")
	runSessionTestGit(t, repoDir, "commit", "-m", "initial")

	// A normal checkout is not a linked worktree.
	_, _, _, _, mgr := setupTestEnv(t, nil)

	lookup := func(workDir string) sandbox.FilesystemPolicy {
		cfg := mgr.cfg
		cfg.WorkDir = workDir

		sess, err := session.New(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer closeTestResource(t, sess)

		return sess.Sandbox.Filesystem()
	}
	if policy := lookup(repoDir); len(policy.ExtraWritePaths) != 0 {
		t.Fatalf("normal checkout: %+v", policy)
	}

	if policy := lookup(t.TempDir()); len(policy.ExtraWritePaths) != 0 {
		t.Fatalf("plain directory: %+v", policy)
	}
	wtDir := filepath.Join(t.TempDir(), "wt")
	runSessionTestGit(t, repoDir, "worktree", "add", "--detach", wtDir, "HEAD")

	policy := lookup(wtDir)

	common := fsutils.ResolveDeepestExisting(filepath.Join(repoDir, ".git"))
	if !slices.Contains(policy.ExtraWritePaths, common) {
		t.Fatalf("worktree missing shared git directory: %+v", policy)
	}

	for _, name := range []string{"config", "hooks"} {
		if !slices.Contains(policy.DeniedWritePaths, filepath.Join(common, name)) {
			t.Fatalf("missing %s protection: %+v", name, policy)
		}
	}
}

func TestSandboxFilesystemPolicyIncludesProtectedPaths(t *testing.T) {
	_, _, _, _, mgr := setupTestEnv(t, nil)

	sess, err := session.New(t.Context(), mgr.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, sess)
	workDir := fsutils.ResolveDeepestExisting(sess.WorkDir)
	policy := sess.Sandbox.Filesystem()

	if len(policy.DeniedReadPaths) == 0 {
		t.Fatalf("expected credential read masks in policy: %+v", policy)
	}

	if !slices.Contains(policy.DeniedWritePaths, filepath.Join(workDir, ".agents")) {
		t.Fatalf("policy missing .agents write deny: %v", policy.DeniedWritePaths)
	}

	if !slices.Contains(policy.DeniedWritePaths, filepath.Join(workDir, ".git", "hooks")) {
		t.Fatalf("policy missing .git/hooks write deny: %v", policy.DeniedWritePaths)
	}
}
