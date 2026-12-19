//go:build darwin

package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSeatbeltProfile(t *testing.T) {
	base := seatbeltParams{
		WorkDir: "/tmp/work", RealWorkDir: "/private/tmp/work",
		TempDir: "/tmp/temp", RealTempDir: "/private/tmp/temp",
	}

	darwinRW := buildSeatbeltProfile(base)
	for _, want := range []string{
		`(allow file-write* (subpath "/tmp/work"))`,
		`(allow file-write* (subpath "/private/tmp/work"))`,
		`(allow file-write* (subpath "/tmp/temp"))`,
		`(allow file-write* (subpath "/private/tmp/temp"))`,
	} {
		if !strings.Contains(darwinRW, want) {
			t.Fatalf("darwin RW profile missing %s:\n%s", want, darwinRW)
		}
	}

	if !strings.Contains(darwinRW, "(allow network*)") {
		t.Fatalf("darwin RW profile missing network allow:\n%s", darwinRW)
	}

	if strings.Contains(darwinRW, "(deny file-read*)") {
		t.Fatalf("darwin profile without denied paths must not deny reads:\n%s", darwinRW)
	}

	roParams := base
	roParams.ReadOnly = true
	roParams.NetworkDisabled = true

	darwinRO := buildSeatbeltProfile(roParams)
	for _, want := range []string{
		`(deny file-write* (subpath "/tmp/work"))`,
		`(deny file-write* (subpath "/private/tmp/work"))`,
		`(allow file-write* (subpath "/tmp/temp"))`,
		`(allow file-write* (subpath "/private/tmp/temp"))`,
	} {
		if !strings.Contains(darwinRO, want) {
			t.Fatalf("darwin RO profile missing %s:\n%s", want, darwinRO)
		}
	}

	if strings.Contains(darwinRO, "(allow network*)") {
		t.Fatalf("darwin network-disabled profile should not allow network:\n%s", darwinRO)
	}

	proxyParams := base
	proxyParams.NetworkAllowlist = true
	proxyParams.ProxyPort = 45123

	darwinProxy := buildSeatbeltProfile(proxyParams)
	if !strings.Contains(darwinProxy, `(allow network-outbound (remote ip "localhost:45123"))`) {
		t.Fatalf("darwin allowlist profile must pin outbound traffic to the proxy port:\n%s", darwinProxy)
	}

	if !strings.Contains(darwinProxy, `(allow network-bind (local ip "localhost:*"))`) {
		t.Fatalf("darwin allowlist profile must allow ephemeral client binds:\n%s", darwinProxy)
	}

	if strings.Contains(darwinProxy, "(allow network*)") {
		t.Fatalf("darwin allowlist profile must not blanket-allow network:\n%s", darwinProxy)
	}

	// Fail-closed: an allowlist posture whose proxy never started must not
	// fall back to unrestricted network access.
	proxyNoPort := proxyParams
	proxyNoPort.ProxyPort = 0

	darwinNoPort := buildSeatbeltProfile(proxyNoPort)
	if strings.Contains(darwinNoPort, "(allow network*)") || strings.Contains(darwinNoPort, "network-outbound") {
		t.Fatalf("allowlist without a proxy port must deny all network:\n%s", darwinNoPort)
	}

	proxyDisabled := proxyParams
	proxyDisabled.NetworkDisabled = true

	darwinProxyDisabled := buildSeatbeltProfile(proxyDisabled)
	if strings.Contains(darwinProxyDisabled, "network-outbound") ||
		strings.Contains(darwinProxyDisabled, "(allow network*)") {
		t.Fatalf("network-disabled must win over an active proxy port:\n%s", darwinProxyDisabled)
	}

	policyParams := base
	policyParams.Filesystem = FilesystemPolicy{
		DeniedReadPaths: []string{"/tmp/fake-home/.ssh", "/tmp/fake-home/config/tasksmith/.env", "  "},
	}

	darwinDenied := buildSeatbeltProfile(policyParams)
	if !strings.Contains(darwinDenied, `(deny file-read* (subpath "/tmp/fake-home/.ssh"))`) {
		t.Fatalf("darwin profile missing credential read deny:\n%s", darwinDenied)
	}

	if !strings.Contains(darwinDenied, `(deny file-read* (subpath "/tmp/fake-home/config/tasksmith/.env"))`) {
		t.Fatalf("darwin profile missing global .env read deny:\n%s", darwinDenied)
	}
	// Read denies must be emitted after the blanket read allow so Seatbelt's
	// last-match resolution makes them effective.
	allowIdx := strings.Index(darwinDenied, "(allow file-read*)")

	denyIdx := strings.Index(darwinDenied, "(deny file-read*")
	if allowIdx < 0 || denyIdx < 0 || denyIdx < allowIdx {
		t.Fatalf("credential read deny must appear after blanket read allow:\n%s", darwinDenied)
	}
}

func TestBuildSeatbeltProfileExtraAndDeniedWritePaths(t *testing.T) {
	params := seatbeltParams{
		WorkDir: "/tmp/work", RealWorkDir: "/tmp/work",
		TempDir: "/tmp/temp", RealTempDir: "/tmp/temp",
		Filesystem: FilesystemPolicy{
			ExtraWritePaths:  []string{"/tmp/main-repo/.git"},
			DeniedWritePaths: []string{"/tmp/work/.agents", "/tmp/work/.git/hooks", "/tmp/main-repo/.git/config"},
		},
	}
	profile := buildSeatbeltProfile(params)

	if !strings.Contains(profile, `(allow file-write* (subpath "/tmp/main-repo/.git"))`) {
		t.Fatalf("darwin profile missing extra write path allow:\n%s", profile)
	}

	for _, denied := range []string{"/tmp/work/.agents", "/tmp/work/.git/hooks", "/tmp/main-repo/.git/config"} {
		if !strings.Contains(profile, `(deny file-write* (subpath "`+denied+`"))`) {
			t.Fatalf("darwin profile missing protected write deny for %s:\n%s", denied, profile)
		}
	}

	// DeniedWritePaths denies must be emitted after every write allow so
	// Seatbelt's last-match resolution keeps protected paths read-only.
	lastAllow := strings.LastIndex(profile, "(allow file-write*")

	firstDeny := strings.Index(profile, "(deny file-write* (subpath \"/tmp/work/.agents\")")
	if lastAllow < 0 || firstDeny < 0 || firstDeny < lastAllow {
		t.Fatalf("protected write deny must appear after all write allows:\n%s", profile)
	}

	// A read-only session must not open ExtraWritePaths at all.
	roParams := params
	roParams.ReadOnly = true

	roProfile := buildSeatbeltProfile(roParams)
	if strings.Contains(roProfile, `(allow file-write* (subpath "/tmp/main-repo/.git"))`) {
		t.Fatalf("read-only profile must not allow extra write paths:\n%s", roProfile)
	}
}

func TestBuildSeatbeltProfileReadRuleOrdering(t *testing.T) {
	params := seatbeltParams{
		WorkDir: "/tmp/work", RealWorkDir: "/tmp/work",
		Filesystem: FilesystemPolicy{
			DeniedReadPaths: []string{"/tmp/fake-home/u/.ssh", "/tmp/fake-home/u/.ssh/id_ed25519"},
			AllowReadPaths:  []string{"/tmp/fake-home/u/.ssh/keys"},
		},
	}
	profile := buildSeatbeltProfile(params)

	idxBroadDeny := strings.Index(profile, `(deny file-read* (subpath "/tmp/fake-home/u/.ssh"))`)
	idxAllow := strings.Index(profile, `(allow file-read* (subpath "/tmp/fake-home/u/.ssh/keys"))`)

	idxNarrowDeny := strings.Index(profile, `(deny file-read* (subpath "/tmp/fake-home/u/.ssh/id_ed25519"))`)
	if idxBroadDeny < 0 || idxAllow < 0 || idxNarrowDeny < 0 {
		t.Fatalf("profile missing breadth-ordered read rules:\n%s", profile)
	}
	// Broadest-to-narrowest ordering so Seatbelt's last-match resolution lets
	// the narrowest rule win: broad deny < re-open allow < narrow re-mask deny.
	if idxBroadDeny >= idxAllow || idxAllow >= idxNarrowDeny {
		t.Fatalf("read rules must be ordered broadest to narrowest (deny, allow, deny):\n%s", profile)
	}
}

func TestBuildSeatbeltProfileDenyWinsExactTie(t *testing.T) {
	params := seatbeltParams{
		WorkDir: "/tmp/work", RealWorkDir: "/tmp/work",
		Filesystem: FilesystemPolicy{
			DeniedReadPaths: []string{"/tmp/fake-home/u/.ssh"},
			AllowReadPaths:  []string{"/tmp/fake-home/u/.ssh"},
		},
	}
	profile := buildSeatbeltProfile(params)
	allowIdx := strings.Index(profile, `(allow file-read* (subpath "/tmp/fake-home/u/.ssh"))`)

	denyIdx := strings.Index(profile, `(deny file-read* (subpath "/tmp/fake-home/u/.ssh"))`)
	if allowIdx < 0 || denyIdx < 0 || denyIdx < allowIdx {
		t.Fatalf("deny must be emitted after allow on an exact-tie path:\n%s", profile)
	}
}

func TestBuildSeatbeltProfileReopensOwnRootsUnderBroadDeny(t *testing.T) {
	params := seatbeltParams{
		WorkDir: "/tmp/fake-home/u/project", RealWorkDir: "/tmp/fake-home/u/project",
		TempDir: "/tmp/fake-home/u/tmp", RealTempDir: "/tmp/fake-home/u/tmp",
		Filesystem: FilesystemPolicy{DeniedReadPaths: []string{"/tmp/fake-home/u"}},
	}
	profile := buildSeatbeltProfile(params)

	maskIdx := strings.Index(profile, `(deny file-read* (subpath "/tmp/fake-home/u"))`)
	workIdx := strings.Index(profile, `(allow file-read* (subpath "/tmp/fake-home/u/project"))`)

	tempIdx := strings.Index(profile, `(allow file-read* (subpath "/tmp/fake-home/u/tmp"))`)
	if maskIdx < 0 || workIdx < 0 || tempIdx < 0 {
		t.Fatalf("profile must re-open its own roots under a broad deny:\n%s", profile)
	}

	if workIdx <= maskIdx || tempIdx <= maskIdx {
		t.Fatalf("root re-opens must be emitted after the broader deny so last-match wins:\n%s", profile)
	}
}

func TestBuildSeatbeltProfileManagedWorktreeAndExtraWritePrecedence(t *testing.T) {
	dataDir := "/tmp/xdg/tasksmith"
	wsDataDir := filepath.Join(dataDir, "workspaces", "h1")
	workDir := filepath.Join(wsDataDir, "trees", "t1")
	permFile := filepath.Join(wsDataDir, "permissions.json")

	agents := filepath.Join(workDir, ".agents")
	wsManifest := filepath.Join(workDir, "WORKSPACE.md")
	gitHooks := filepath.Join(workDir, ".git", "hooks")
	gitConfig := filepath.Join(workDir, ".git", "config")
	bashrc := filepath.Join(workDir, ".bashrc")

	profile := buildSeatbeltProfile(seatbeltParams{
		WorkDir:     workDir,
		RealWorkDir: workDir,
		TempDir:     "/tmp/sbx-temp",
		RealTempDir: "/tmp/sbx-temp",
		Filesystem: FilesystemPolicy{
			ExtraWritePaths: []string{permFile},
			DeniedWritePaths: []string{
				dataDir,
				agents,
				wsManifest,
				gitHooks,
				gitConfig,
				bashrc,
			},
			ReopenWriteUnder: []string{dataDir},
		},
	})

	extraIdx := strings.Index(profile, `(allow file-write* (subpath "`+permFile+`"))`)
	dataDenyIdx := strings.Index(profile, `(deny file-write* (subpath "`+dataDir+`"))`)
	workAllowIdx := strings.Index(profile, `(allow file-write* (subpath "`+workDir+`"))`)

	if extraIdx < 0 || dataDenyIdx < 0 || workAllowIdx < 0 {
		t.Fatalf("missing expected rules in profile:\n%s", profile)
	}

	if extraIdx >= dataDenyIdx {
		t.Fatalf("user ExtraWritePaths must be overridden by DeniedWritePaths:\n%s", profile)
	}

	if dataDenyIdx >= workAllowIdx {
		t.Fatalf("managed worktree allow must follow broader XDG store deny:\n%s", profile)
	}

	for _, protected := range []string{agents, wsManifest, gitHooks, gitConfig, bashrc} {
		idx := strings.Index(profile, `(deny file-write* (subpath "`+protected+`"))`)
		if idx < 0 || idx <= workAllowIdx {
			t.Fatalf("narrower protected deny %q must follow worktree allow:\n%s", protected, profile)
		}
	}

	// An explicit denyWrite on WorkDir itself must still land after WorkDir's allow and win.
	tieProfile := buildSeatbeltProfile(seatbeltParams{
		WorkDir:     workDir,
		RealWorkDir: workDir,
		Filesystem: FilesystemPolicy{
			DeniedWritePaths: []string{dataDir, workDir},
			ReopenWriteUnder: []string{dataDir},
		},
	})

	tieAllow := strings.Index(tieProfile, `(allow file-write* (subpath "`+workDir+`"))`)
	tieDeny := strings.Index(tieProfile, `(deny file-write* (subpath "`+workDir+`"))`)

	if tieAllow < 0 || tieDeny < 0 || tieDeny <= tieAllow {
		t.Fatalf("explicit deny on workDir must follow allow on equal breadth:\n%s", tieProfile)
	}
}

func TestBuildSeatbeltProfileReopenWriteUnderRestrictions(t *testing.T) {
	dataDir := "/tmp/xdg/tasksmith"
	wsDataDir := filepath.Join(dataDir, "workspaces", "h1")
	treesDir := filepath.Join(wsDataDir, "trees")
	worktree := filepath.Join(treesDir, "child1")
	worktreeAgents := filepath.Join(worktree, ".agents")

	t.Run("non-worktree XDG workDir stays write-denied", func(t *testing.T) {
		profile := buildSeatbeltProfile(seatbeltParams{
			WorkDir:     wsDataDir,
			RealWorkDir: wsDataDir,
			TempDir:     "/tmp/sbx-temp",
			RealTempDir: "/tmp/sbx-temp",
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{dataDir},
			},
		})

		allowIdx := strings.Index(profile, `(allow file-write* (subpath "`+wsDataDir+`"))`)
		denyIdx := strings.Index(profile, `(deny file-write* (subpath "`+dataDir+`"))`)

		if allowIdx < 0 || denyIdx < 0 || denyIdx <= allowIdx {
			t.Fatalf("expected dataDir deny after non-worktree WorkDir allow:\n%s", profile)
		}
	})

	t.Run("user denyWrite ancestor wins over WorkDir", func(t *testing.T) {
		archiveDir := "/tmp/archive"
		repoDir := filepath.Join(archiveDir, "repo")

		profile := buildSeatbeltProfile(seatbeltParams{
			WorkDir:     repoDir,
			RealWorkDir: repoDir,
			TempDir:     "/tmp/sbx-temp",
			RealTempDir: "/tmp/sbx-temp",
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{archiveDir},
			},
		})

		allowIdx := strings.Index(profile, `(allow file-write* (subpath "`+repoDir+`"))`)
		denyIdx := strings.Index(profile, `(deny file-write* (subpath "`+archiveDir+`"))`)

		if allowIdx < 0 || denyIdx < 0 || denyIdx <= allowIdx {
			t.Fatalf("expected user denyWrite ancestor after WorkDir allow:\n%s", profile)
		}
	})

	t.Run("unauthorized extra deny ancestor blocks ReopenWriteUnder", func(t *testing.T) {
		profile := buildSeatbeltProfile(seatbeltParams{
			WorkDir:     worktree,
			RealWorkDir: worktree,
			TempDir:     "/tmp/sbx-temp",
			RealTempDir: "/tmp/sbx-temp",
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{dataDir, treesDir, worktreeAgents},
				ReopenWriteUnder: []string{dataDir},
			},
		})

		allowIdx := strings.Index(profile, `(allow file-write* (subpath "`+worktree+`"))`)
		treesDenyIdx := strings.Index(profile, `(deny file-write* (subpath "`+treesDir+`"))`)

		if allowIdx < 0 || treesDenyIdx < 0 || treesDenyIdx <= allowIdx {
			t.Fatalf("expected unauthorized treesDir deny after worktree allow:\n%s", profile)
		}
	})

	t.Run("authorized managed worktree reopens above dataDir while keeping .agents denied", func(t *testing.T) {
		profile := buildSeatbeltProfile(seatbeltParams{
			WorkDir:     worktree,
			RealWorkDir: worktree,
			TempDir:     "/tmp/sbx-temp",
			RealTempDir: "/tmp/sbx-temp",
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{dataDir, worktreeAgents},
				ReopenWriteUnder: []string{dataDir},
			},
		})

		dataDenyIdx := strings.Index(profile, `(deny file-write* (subpath "`+dataDir+`"))`)
		allowIdx := strings.Index(profile, `(allow file-write* (subpath "`+worktree+`"))`)
		agentsDenyIdx := strings.Index(profile, `(deny file-write* (subpath "`+worktreeAgents+`"))`)

		if dataDenyIdx < 0 || allowIdx < 0 || agentsDenyIdx < 0 {
			t.Fatalf("missing expected rules in profile:\n%s", profile)
		}

		if allowIdx <= dataDenyIdx || agentsDenyIdx <= allowIdx {
			t.Fatalf("expected dataDir(deny) < worktree(allow) < .agents(deny):\n%s", profile)
		}
	})
}

func TestSeatbeltManagedWorktreeRealExecution(t *testing.T) {
	if err := NativeAvailable(); err != nil {
		t.Skipf("native backend unavailable: %v", err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(root, "xdg", "tasksmith")
	wsDataDir := filepath.Join(dataDir, "workspaces", "h1")
	workDir := filepath.Join(wsDataDir, "trees", "t1")
	agentsDir := filepath.Join(workDir, ".agents")
	gitHooksDir := filepath.Join(workDir, ".git", "hooks")
	wsManifest := filepath.Join(workDir, "WORKSPACE.md")
	permFile := filepath.Join(wsDataDir, "permissions.json")
	newSecret := filepath.Join(wsDataDir, "new-secret.json")

	for _, dir := range []string{agentsDir, gitHooksDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(permFile, []byte(`{"schema":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	sbx, err := New(Config{
		WorkDir: workDir,
		Mode:    ModeNative,
		Filesystem: FilesystemPolicy{
			ExtraWritePaths: []string{permFile},
			DeniedWritePaths: []string{
				dataDir,
				agentsDir,
				wsManifest,
				gitHooksDir,
			},
			ReopenWriteUnder: []string{dataDir},
		},
	})
	if err != nil {
		t.Fatalf("New sandbox: %v", err)
	}
	defer checkClose(t, sbx)

	res, err := sbx.Proc().Exec(t.Context(), Command{
		Name: "/bin/sh",
		Args: []string{"-c", "mkdir -p foo && touch foo/bar"},
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("expected worktree write to succeed, got exit=%d err=%v stderr=%s", res.ExitCode, err, res.Stderr)
	}

	if _, err := os.Stat(filepath.Join(workDir, "foo", "bar")); err != nil {
		t.Fatalf("expected foo/bar to exist in worktree: %v", err)
	}

	for _, denied := range []string{
		filepath.Join(agentsDir, "x"),
		wsManifest,
		filepath.Join(gitHooksDir, "pre-commit"),
		permFile,
		newSecret,
	} {
		res, err := sbx.Proc().Exec(t.Context(), Command{
			Name: "/bin/sh",
			Args: []string{"-c", `touch "$1"`, "--", denied},
		})
		if err == nil && res.ExitCode == 0 {
			t.Fatalf("expected write to %q to fail under Seatbelt, but it succeeded", denied)
		}
	}

	t.Run("non-worktree inside XDG data store stays write-denied", func(t *testing.T) {
		nonWorktreeSbx, err := New(Config{
			WorkDir: wsDataDir,
			Mode:    ModeNative,
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{dataDir},
			},
		})
		if err != nil {
			t.Fatalf("New non-worktree sandbox: %v", err)
		}
		defer checkClose(t, nonWorktreeSbx)

		for _, target := range []string{
			permFile,
			filepath.Join(wsDataDir, "escalate.txt"),
		} {
			res, err := nonWorktreeSbx.Proc().Exec(t.Context(), Command{
				Name: "/bin/sh",
				Args: []string{"-c", `touch "$1"`, "--", target},
			})
			if err == nil && res.ExitCode == 0 {
				t.Fatalf("expected write to %q inside non-worktree XDG WorkDir to fail under Seatbelt", target)
			}
		}
	})
}

func TestSeatbeltSessionScratchpadAndReadDirs(t *testing.T) {
	dataDir := "/fixture/.local/share/tasksmith"
	scratchDir := dataDir + "/workspaces/h1/sessions/c1/scratchpad"
	parentScratch := dataDir + "/workspaces/h1/sessions/p1/scratchpad"

	rwProfile := buildSeatbeltProfile(seatbeltParams{
		WorkDir:          "/fixture/project",
		RealWorkDir:      "/fixture/project",
		TempDir:          "/tmp/sbx-temp",
		RealTempDir:      "/tmp/sbx-temp",
		SessionWriteDirs: []string{scratchDir},
		SessionReadDirs:  []string{parentScratch},
		Filesystem: FilesystemPolicy{
			DeniedWritePaths: []string{dataDir},
			DeniedReadPaths:  []string{"/fixture"},
		},
	})

	dataDenyIdx := strings.Index(rwProfile, `(deny file-write* (subpath "`+dataDir+`"))`)
	scratchAllowIdx := strings.Index(rwProfile, `(allow file-write* (subpath "`+scratchDir+`"))`)

	if dataDenyIdx < 0 || scratchAllowIdx < 0 || scratchAllowIdx <= dataDenyIdx {
		t.Fatalf("expected scratchpad write reopen after dataDir deny:\n%s", rwProfile)
	}

	if strings.Contains(rwProfile, `(allow file-write* (subpath "`+parentScratch+`"))`) {
		t.Fatalf("parent read-only scratchpad must never be writable:\n%s", rwProfile)
	}

	for _, dir := range []string{scratchDir, parentScratch} {
		if !strings.Contains(rwProfile, `(allow file-read* (subpath "`+dir+`"))`) {
			t.Fatalf("expected %q reopened for read:\n%s", dir, rwProfile)
		}
	}

	roProfile := buildSeatbeltProfile(seatbeltParams{
		WorkDir:          "/fixture/project",
		RealWorkDir:      "/fixture/project",
		TempDir:          "/tmp/sbx-temp",
		RealTempDir:      "/tmp/sbx-temp",
		ReadOnly:         true,
		SessionWriteDirs: []string{scratchDir},
		SessionReadDirs:  []string{parentScratch},
		Filesystem: FilesystemPolicy{
			DeniedWritePaths: []string{dataDir},
		},
	})

	if strings.Contains(roProfile, `(allow file-write* (subpath "`+scratchDir+`"))`) {
		t.Fatalf("ReadOnly profile must not grant child process write access to scratchpad:\n%s", roProfile)
	}
}
