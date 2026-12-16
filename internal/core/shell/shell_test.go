package shell_test

import (
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/shell"
)

type fakeFileInfo struct {
	name string
	dir  bool
	mode fs.FileMode
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.dir }
func (f fakeFileInfo) Sys() any           { return nil }

func makeStatProbe(files map[string]fakeFileInfo, caseInsensitive bool) func(string) (os.FileInfo, error) {
	norm := make(map[string]fakeFileInfo, len(files))

	for k, v := range files {
		key := k
		if caseInsensitive {
			key = strings.ToLower(k)
		}

		norm[key] = v
	}

	return func(p string) (os.FileInfo, error) {
		key := p
		if caseInsensitive {
			key = strings.ToLower(p)
		}

		info, ok := norm[key]
		if !ok {
			return nil, os.ErrNotExist
		}

		return info, nil
	}
}

func TestResolveUnixAutoAndExplicit(t *testing.T) {
	stat := makeStatProbe(map[string]fakeFileInfo{
		"/bin/sh":            {name: "sh", mode: 0o755},
		"/usr/local/bin/zsh": {name: "zsh", mode: 0o755},
		"/opt/bin/pwsh":      {name: "pwsh", mode: 0o755},
		"/tmp/not-exec":      {name: "not-exec", mode: 0o644},
	}, false)

	env := map[string]string{
		"PATH": "/opt/bin:/usr/local/bin:/bin",
	}

	got, err := shell.Resolve(shell.ResolverConfig{
		GOOS: "linux",
		Env:  env,
		Stat: stat,
	})
	if err != nil {
		t.Fatalf("Resolve(unix auto): %v", err)
	}

	if got.Name != "sh" ||
		got.Path != "/bin/sh" ||
		got.Flavor != shell.ShellFlavorPOSIX ||
		!slices.Equal(got.Args, []string{"-c"}) {
		t.Fatalf("unexpected unix auto shell: %+v", got)
	}

	gotZsh, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "darwin",
		Preference: "zsh",
		Env:        env,
		Stat:       stat,
	})
	if err != nil {
		t.Fatalf("Resolve(unix zsh): %v", err)
	}

	if gotZsh.Name != "zsh" ||
		gotZsh.Path != "/usr/local/bin/zsh" ||
		gotZsh.Flavor != shell.ShellFlavorPOSIX ||
		!slices.Equal(gotZsh.Args, []string{"-c"}) {
		t.Fatalf("unexpected unix zsh shell: %+v", gotZsh)
	}

	// TASKSMITH_SHELL overrides settings.json preference.
	gotPwsh, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "linux",
		Preference: "zsh",
		Env: map[string]string{
			"PATH":            "/opt/bin:/usr/local/bin:/bin",
			"TASKSMITH_SHELL": "pwsh",
		},
		Stat: stat,
	})
	if err != nil {
		t.Fatalf("Resolve(unix pwsh override): %v", err)
	}

	if gotPwsh.Name != "pwsh" ||
		gotPwsh.Path != "/opt/bin/pwsh" ||
		gotPwsh.Flavor != shell.ShellFlavorPowerShell ||
		!slices.Equal(gotPwsh.Args, []string{"-NoProfile", "-NonInteractive", "-Command"}) {
		t.Fatalf("unexpected unix pwsh shell: %+v", gotPwsh)
	}

	// Non-executable explicit path or missing binary fails without falling back.
	if _, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "linux",
		Preference: "/tmp/not-exec",
		Env:        env,
		Stat:       stat,
	}); err == nil {
		t.Fatal("expected error for non-executable shell path")
	}

	if _, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "linux",
		Preference: "nonexistent-shell",
		Env:        env,
		Stat:       stat,
	}); err == nil {
		t.Fatal("expected error for missing shell binary")
	}
}

func TestResolveWindowsAutoProbeOrderAndWSLExclusion(t *testing.T) {
	baseEnv := map[string]string{
		"SystemRoot":        `C:\Windows`,
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"LOCALAPPDATA":      `C:\Users\Alice\AppData\Local`,
		"Path":              `C:\Windows\System32;C:\Users\Alice\AppData\Local\Microsoft\WindowsApps`,
	}

	// 1. pwsh wins over powershell and Git Bash.
	statAll := makeStatProbe(map[string]fakeFileInfo{
		`C:\Program Files\PowerShell\7\pwsh.exe`:                    {name: "pwsh.exe", mode: 0o666},
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`: {name: "powershell.exe", mode: 0o666},
		`C:\Program Files\Git\bin\bash.exe`:                         {name: "bash.exe", mode: 0o666},
		`C:\Windows\System32\bash.exe`:                              {name: "bash.exe", mode: 0o666},
	}, true)

	got, err := shell.Resolve(shell.ResolverConfig{
		GOOS: "windows",
		Env:  baseEnv,
		Stat: statAll,
	})
	if err != nil {
		t.Fatalf("Resolve(windows auto pwsh): %v", err)
	}

	if got.Name != "pwsh.exe" ||
		got.Path != `C:\Program Files\PowerShell\7\pwsh.exe` ||
		got.Flavor != shell.ShellFlavorPowerShell ||
		!slices.Equal(got.Args, []string{"-NoProfile", "-NonInteractive", "-Command"}) {
		t.Fatalf("unexpected windows auto pwsh: %+v", got)
	}

	// 2. Without pwsh, falls back to powershell.exe.
	statPS := makeStatProbe(map[string]fakeFileInfo{
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`: {name: "powershell.exe", mode: 0o666},
		`C:\Program Files\Git\bin\bash.exe`:                         {name: "bash.exe", mode: 0o666},
	}, true)

	got, err = shell.Resolve(shell.ResolverConfig{
		GOOS: "windows",
		Env:  baseEnv,
		Stat: statPS,
	})
	if err != nil {
		t.Fatalf("Resolve(windows auto powershell): %v", err)
	}

	if got.Name != "powershell.exe" ||
		got.Path != `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` ||
		got.Flavor != shell.ShellFlavorPowerShell {
		t.Fatalf("unexpected windows auto powershell: %+v", got)
	}

	// 3. Without pwsh or powershell, falls back to Git Bash (skipping WSL System32\bash.exe & WindowsApps\bash.exe).
	statGitBash := makeStatProbe(map[string]fakeFileInfo{
		`C:\Windows\System32\bash.exe`:                                {name: "bash.exe", mode: 0o666},
		`C:\Users\Alice\AppData\Local\Microsoft\WindowsApps\bash.exe`: {name: "bash.exe", mode: 0o666},
		`C:\Program Files\Git\usr\bin\bash.exe`:                       {name: "bash.exe", mode: 0o666},
	}, true)

	got, err = shell.Resolve(shell.ResolverConfig{
		GOOS: "windows",
		Env:  baseEnv,
		Stat: statGitBash,
	})
	if err != nil {
		t.Fatalf("Resolve(windows auto git-bash): %v", err)
	}

	if got.Name != "bash.exe" ||
		got.Path != `C:\Program Files\Git\usr\bin\bash.exe` ||
		got.Flavor != shell.ShellFlavorPOSIX ||
		!slices.Equal(got.Args, []string{"-c"}) {
		t.Fatalf("unexpected windows auto git-bash: %+v", got)
	}

	// 4. Only WSL System32\bash.exe and WindowsApps\bash.exe present: must reject and fail.
	statOnlyWSL := makeStatProbe(map[string]fakeFileInfo{
		`C:\Windows\System32\bash.exe`:                                {name: "bash.exe", mode: 0o666},
		`C:\Users\Alice\AppData\Local\Microsoft\WindowsApps\bash.exe`: {name: "bash.exe", mode: 0o666},
	}, true)

	if _, err := shell.Resolve(shell.ResolverConfig{
		GOOS: "windows",
		Env:  baseEnv,
		Stat: statOnlyWSL,
	}); err == nil {
		t.Fatal("expected error when only WSL bash.exe shims exist")
	}

	if _, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "windows",
		Preference: "git-bash",
		Env:        baseEnv,
		Stat:       statOnlyWSL,
	}); err == nil {
		t.Fatal("expected git-bash preference to reject WSL bash.exe shims")
	}
}

func TestResolveWindowsExplicitAndCustom(t *testing.T) {
	env := map[string]string{
		"SystemRoot": `C:\Windows`,
		"Path":       `C:\Tools;C:\msys64\usr\bin`,
		"PATHEXT":    ".EXE;.CMD;.BAT",
	}

	stat := makeStatProbe(map[string]fakeFileInfo{
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`: {name: "powershell.exe", mode: 0o666},
		`C:\Tools\my-pwsh.exe`:       {name: "my-pwsh.exe", mode: 0o666},
		`C:\msys64\usr\bin\bash.exe`: {name: "bash.exe", mode: 0o666},
		`C:\Tools\custom-sh.cmd`:     {name: "custom-sh.cmd", mode: 0o666},
	}, true)

	// Explicit powershell preset selects powershell even if pwsh is absent.
	gotPS, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "windows",
		Preference: "powershell",
		Env:        env,
		Stat:       stat,
	})
	if err != nil {
		t.Fatalf("Resolve(windows powershell): %v", err)
	}

	if gotPS.Name != "powershell.exe" || gotPS.Flavor != shell.ShellFlavorPowerShell {
		t.Fatalf("unexpected powershell result: %+v", gotPS)
	}

	// Explicit git-bash finds msys64 bash.exe on PATH.
	gotGitBash, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "windows",
		Preference: "git-bash",
		Env:        env,
		Stat:       stat,
	})
	if err != nil {
		t.Fatalf("Resolve(windows git-bash): %v", err)
	}

	if gotGitBash.Path != `C:\msys64\usr\bin\bash.exe` || gotGitBash.Flavor != shell.ShellFlavorPOSIX {
		t.Fatalf("unexpected git-bash result: %+v", gotGitBash)
	}

	// Custom bare name resolves via PATHEXT and infers flavor.
	gotCmd, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "windows",
		Preference: "custom-sh",
		Env:        env,
		Stat:       stat,
	})
	if err != nil {
		t.Fatalf("Resolve(windows custom-sh.cmd via PATH): %v", err)
	}

	if gotCmd.Path != `C:\Tools\custom-sh.cmd` || gotCmd.Flavor != shell.ShellFlavorPOSIX {
		t.Fatalf("unexpected custom-sh.cmd result: %+v", gotCmd)
	}

	// Custom explicit path with lowercase drive normalizes and infers POSIX for non-pwsh.
	gotCustom, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "windows",
		Preference: `c:\tools\my-pwsh.exe`,
		Env:        env,
		Stat:       stat,
	})
	if err != nil {
		t.Fatalf("Resolve(windows custom path): %v", err)
	}

	if gotCustom.Path != `C:\tools\my-pwsh.exe` || gotCustom.Flavor != shell.ShellFlavorPOSIX {
		t.Fatalf("unexpected custom path result: %+v", gotCustom)
	}

	// Missing explicit pwsh must NOT fall back to powershell.exe.
	if _, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       "windows",
		Preference: "pwsh",
		Env: map[string]string{
			"SystemRoot": `C:\Windows`,
		},
		Stat: stat,
	}); err == nil {
		t.Fatal("expected error when explicit pwsh is missing (no silent fallback)")
	}
}

func TestValidatePreference(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"AUTO", "auto"},
		{"  PwSh ", "pwsh"},
		{"PowerShell", "powershell"},
		{"GIT-BASH", "git-bash"},
		{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files\Git\bin\bash.exe`},
		{"/opt/homebrew/bin/zsh", "/opt/homebrew/bin/zsh"},
	}

	for _, tc := range valid {
		got, err := shell.ValidatePreference(tc.in)
		if err != nil {
			t.Fatalf("ValidatePreference(%q) error = %v", tc.in, err)
		}

		if got != tc.want {
			t.Errorf("ValidatePreference(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"", "   ", "pwsh\n", "bash\x00"} {
		if _, err := shell.ValidatePreference(bad); err == nil {
			t.Errorf("ValidatePreference(%q) expected error, got nil", bad)
		}
	}
}
