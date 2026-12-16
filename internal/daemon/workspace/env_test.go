package workspace_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestProbeRuntimeEnvBinaryAvailabilityAndMetadata(t *testing.T) {
	binDir := t.TempDir()

	// Create executable fake git and rg binaries, plus a non-executable gh file.
	for _, name := range []string{"git", "rg"} {
		fileName := name
		content := "#!/bin/sh\nexit 0\n"

		if runtime.GOOS == "windows" {
			fileName += ".cmd"
			content = "@exit /b 0\r\n"
		}

		p := filepath.Join(binDir, fileName)
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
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

	if runtime.GOOS == "windows" {
		if got.Shell == "" || got.ShellFlavor != "powershell" {
			t.Errorf("Windows Shell = %q (flavor=%q), want non-empty powershell", got.Shell, got.ShellFlavor)
		}
	} else if got.Shell != "/bin/zsh" {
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

	fileName := "git"
	script := "#!/bin/sh\necho invoked > " + marker + "\nexit 0\n"

	if runtime.GOOS == "windows" {
		fileName = "git.cmd"
		script = "@echo off\r\necho invoked > \"" + marker + "\"\r\nexit /b 0\r\n"
	}

	if err := os.WriteFile(filepath.Join(binDir, fileName), []byte(script), 0o755); err != nil {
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

type fakeEnvFileInfo struct {
	name string
	dir  bool
}

func (f fakeEnvFileInfo) Name() string       { return f.name }
func (f fakeEnvFileInfo) Size() int64        { return 0 }
func (f fakeEnvFileInfo) Mode() fs.FileMode  { return 0o666 }
func (f fakeEnvFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeEnvFileInfo) IsDir() bool        { return f.dir }
func (f fakeEnvFileInfo) Sys() any           { return nil }

func TestProbeRuntimeEnvWindowsPATHEXTAndShell(t *testing.T) {
	files := map[string]fakeEnvFileInfo{
		`c:\windows\system32\git.exe`:                               {name: "git.exe"},
		`c:\tools\rg.cmd`:                                           {name: "rg.cmd"},
		`c:\tools\gh.bat`:                                           {name: "gh.bat"},
		`c:\program files\powershell\7\pwsh.exe`:                    {name: "pwsh.exe"},
		`c:\windows\system32\windowspowershell\v1.0\powershell.exe`: {name: "powershell.exe"},
	}

	stat := func(p string) (os.FileInfo, error) {
		info, ok := files[strings.ToLower(p)]
		if !ok {
			return nil, os.ErrNotExist
		}

		return info, nil
	}

	got := workspace.ProbeRuntimeEnv(context.Background(), workspace.ProbeEnvOptions{
		GOOS: "windows",
		SubprocessEnv: map[string]string{
			"SystemRoot":   `C:\Windows`,
			"ProgramFiles": `C:\Program Files`,
			"Path":         `C:\Tools;C:\Windows\System32`,
			"PATHEXT":      ".EXE;.CMD;.BAT",
			"USERPROFILE":  `C:\Users\Alice`,
			"USERNAME":     "alice",
		},
		Stat: stat,
	})

	if !got.GitAvailable || !got.RgAvailable || !got.GhAvailable {
		t.Fatalf("expected PATHEXT binaries available, got git=%v rg=%v gh=%v",
			got.GitAvailable, got.RgAvailable, got.GhAvailable)
	}

	if got.Shell != `C:\Program Files\PowerShell\7\pwsh.exe` || got.ShellFlavor != "powershell" {
		t.Fatalf("unexpected Windows auto shell: shell=%q flavor=%q", got.Shell, got.ShellFlavor)
	}

	if got.Home != `C:\Users\Alice` || got.User != "alice" {
		t.Fatalf("unexpected Windows user/home: user=%q home=%q", got.User, got.Home)
	}

	// Default safe path fallback when Path is omitted still finds System32 binaries and powershell.exe.
	gotDefaultPath := workspace.ProbeRuntimeEnv(context.Background(), workspace.ProbeEnvOptions{
		GOOS:            "windows",
		ShellPreference: "powershell",
		SubprocessEnv: map[string]string{
			"SystemRoot": `C:\Windows`,
		},
		Stat: stat,
	})

	if !gotDefaultPath.GitAvailable {
		t.Fatal("expected GitAvailable via Windows default safe path")
	}

	if gotDefaultPath.Shell != `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` ||
		gotDefaultPath.ShellFlavor != "powershell" {
		t.Fatalf("unexpected explicit powershell result: %+v", gotDefaultPath)
	}
}
