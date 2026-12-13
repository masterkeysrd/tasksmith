package workspace_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestProbeRuntimeEnvBinaryAvailabilityAndMetadata(t *testing.T) {
	binDir := t.TempDir()

	// Create executable fake git and rg binaries, plus a non-executable gh file.
	for _, name := range []string{"git", "rg"} {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte("not executable"), 0o644); err != nil {
		t.Fatalf("write gh: %v", err)
	}

	workDir := t.TempDir()
	fixedNow := func() time.Time {
		return time.Date(2026, time.May, 14, 9, 30, 0, 0, time.UTC)
	}

	got := workspace.ProbeRuntimeEnv(context.Background(), workspace.ProbeEnvOptions{
		WorkDir: workDir,
		SubprocessEnv: map[string]string{
			"PATH":         binDir,
			"USER":         "alice",
			"SHELL":        "/bin/zsh",
			"HOME":         filepath.Join(string(filepath.Separator), "home", "testuser"),
			"TERM_PROGRAM": "Ghostty",
			"TERM":         "xterm-256color",
		},
		Now: fixedNow,
	})

	if got.Date != "2026-05-14" {
		t.Errorf("Date = %q, want 2026-05-14", got.Date)
	}

	if got.OS != runtime.GOOS {
		t.Errorf("OS = %q, want %q", got.OS, runtime.GOOS)
	}

	if got.Arch != runtime.GOARCH {
		t.Errorf("Arch = %q, want %q", got.Arch, runtime.GOARCH)
	}

	if got.User != "alice" {
		t.Errorf("User = %q, want alice", got.User)
	}

	if got.Shell != "/bin/zsh" {
		t.Errorf("Shell = %q, want /bin/zsh", got.Shell)
	}

	wantHome := filepath.Join(string(filepath.Separator), "home", "testuser")
	if got.Home != wantHome {
		t.Errorf("Home = %q, want %q", got.Home, wantHome)
	}

	if got.CWD != filepath.Clean(workDir) {
		t.Errorf("CWD = %q, want %q", got.CWD, filepath.Clean(workDir))
	}

	if got.Terminal != "Ghostty" {
		t.Errorf("Terminal = %q, want Ghostty (TERM_PROGRAM takes precedence over TERM)", got.Terminal)
	}

	if !got.GitAvailable {
		t.Error("GitAvailable = false, want true")
	}

	if !got.RgAvailable {
		t.Error("RgAvailable = false, want true")
	}

	if got.GhAvailable {
		t.Error("GhAvailable = true for non-executable file, want false")
	}

	if got.GitRepo || got.GitBranch != "" {
		t.Errorf("non-git dir reported GitRepo=%v GitBranch=%q, want false / empty", got.GitRepo, got.GitBranch)
	}
}

func TestProbeRuntimeEnvRestrictedSkipsGitExecution(t *testing.T) {
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "git-invoked")

	script := "#!/bin/sh\necho invoked > " + marker + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}

	repoDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}

	got := workspace.ProbeRuntimeEnv(context.Background(), workspace.ProbeEnvOptions{
		WorkDir: repoDir,
		SubprocessEnv: map[string]string{
			"PATH": binDir,
		},
		Restricted: true,
	})

	if !got.GitAvailable {
		t.Fatal("GitAvailable = false, want true from PATH stat probe")
	}

	if got.GitRepo || got.GitBranch != "" {
		t.Errorf(
			"restricted workspace reported GitRepo=%v GitBranch=%q, want false / empty",
			got.GitRepo,
			got.GitBranch,
		)
	}

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("restricted probe executed git binary (marker stat err=%v)", err)
	}
}

func TestRuntimeEnvForDirPreservesProbesAndUpdatesWorkDir(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	base := workspace.RuntimeEnv{
		Date:         "2026-01-01",
		OS:           "darwin",
		Arch:         "arm64",
		CWD:          dirA,
		GitRepo:      true,
		GitBranch:    "main",
		GitAvailable: true,
		RgAvailable:  true,
		GhAvailable:  false,
	}

	updated := base.ForDir(context.Background(), dirB, true)

	if updated.CWD != filepath.Clean(dirB) {
		t.Errorf("ForDir CWD = %q, want %q", updated.CWD, filepath.Clean(dirB))
	}

	if !updated.GitAvailable || !updated.RgAvailable || updated.GhAvailable {
		t.Errorf("ForDir lost cached binary probes: %+v", updated)
	}

	if updated.GitRepo || updated.GitBranch != "" {
		t.Errorf("ForDir in restricted dir kept stale git state: repo=%v branch=%q", updated.GitRepo, updated.GitBranch)
	}
}

func TestRenderGlobalsAndMergeGlobalsDoNotMutateInputs(t *testing.T) {
	env := workspace.RuntimeEnv{
		OS:           "linux",
		GitAvailable: true,
	}
	limits := workspace.RuntimeLimits{
		OutputMaxLines: 500,
		OutputMaxBytes: 32768,
	}
	extra := map[string]any{
		"RawArguments": "foo",
	}

	globals := workspace.RenderGlobals(env, limits, extra)
	globals["RawArguments"] = "mutated"

	if extra["RawArguments"] != "foo" {
		t.Fatalf("RenderGlobals mutated caller extra map: %v", extra)
	}

	merged := workspace.MergeGlobals(
		map[string]any{"k": "base", "keep": 1},
		map[string]any{"k": "override"},
	)

	if merged["k"] != "override" || merged["keep"] != 1 {
		t.Fatalf("MergeGlobals = %v, want k=override keep=1", merged)
	}
}
