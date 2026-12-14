package session

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/guard"
	"github.com/masterkeysrd/tasksmith/internal/core/vcs"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
)

// sandboxNetworkPolicy maps the merged sandbox.json network posture onto the
// sandbox backend's network policy. "disabled" removes connectivity;
// "allowlist" (explicit, or implied by a non-empty allowedDomains list via
// sandboxcfg.Effective) routes child traffic through the daemon-side domain
// proxy; otherwise children keep direct access. DeniedDomains always populate
// BlockedHosts, including in open mode, where the in-process Net capability
// still enforces them. Loopback stays permitted for the in-process capability
// and for explicitly listed local targets, matching the posture sessions have
// always had.
func sandboxNetworkPolicy(eff *sandboxcfg.Effective) sandbox.NetworkPolicy {
	policy := sandbox.NetworkPolicy{AllowLoopback: true}
	if eff == nil {
		return policy
	}

	policy.BlockedHosts = append([]string(nil), eff.Network.DeniedDomains...)
	switch eff.Network.Mode {
	case api.SandboxNetworkDisabled:
		policy.Disabled = true
	case api.SandboxNetworkAllowlist:
		policy.Allowlist = true
		policy.AllowedHosts = append([]string(nil), eff.Network.AllowedDomains...)
	}

	return policy
}

// sandboxFilesystemPolicy assembles the native kernel path policy for a
// session work directory: the read-masking floor over host credential stores,
// the non-overridable protected write paths (workspace agent resources, Git
// hooks/config, shell startup dotfiles, and TaskSmith's own XDG stores),
// ReopenWriteUnder authorization when workDir is a daemon-managed worktree
// under $XDG_DATA_HOME/tasksmith, and — when the work directory is a linked
// git worktree — the shared common git directory so `git add`/`git commit` work
// inside the worktree while its hooks and repository config stay tamper-proof.
func sandboxFilesystemPolicy(workDir string) sandbox.FilesystemPolicy {
	policy := sandbox.FilesystemPolicy{
		DeniedReadPaths:  guard.HostCredentialPaths(workDir),
		DeniedWritePaths: guard.ProtectedWorkspaceWritePaths(workDir),
	}

	if guard.IsManagedWorktreeDir(workDir) {
		if dataDir, err := xdg.Home(xdg.VarTypeData); err == nil && strings.TrimSpace(dataDir) != "" {
			policy.ReopenWriteUnder = append(policy.ReopenWriteUnder, dataDir)
		}
	}

	commonDir, extraDeniedWrites := linkedGitWorktreePaths(workDir)
	if commonDir != "" {
		policy.ExtraWritePaths = append(policy.ExtraWritePaths, commonDir)
		policy.DeniedWritePaths = append(policy.DeniedWritePaths, extraDeniedWrites...)
	}

	return policy
}

// linkedGitWorktreePaths detects whether workDir is a linked git worktree
// (where <workDir>/.git is a regular file whose gitdir points into
// <main-repo>/.git/worktrees/<name>) and returns the repository's common git
// directory plus the write-denied subpaths inside it. Outside a linked
// worktree — a plain directory, a normal checkout, or a bare hub — it returns
// empty values, since those topologies keep their Git state inside the sandbox
// root (or outside it entirely).
func linkedGitWorktreePaths(workDir string) (commonDir string, deniedWritePaths []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	info, err := vcs.Inspect(ctx, workDir)
	if err != nil || info == nil || info.Type != vcs.RepoTypeWorktree {
		return "", nil
	}

	commonDir = info.CommonDir
	if commonDir == "" {
		return "", nil
	}

	return commonDir, []string{
		filepath.Join(commonDir, "hooks"),
		filepath.Join(commonDir, "config"),
	}
}
