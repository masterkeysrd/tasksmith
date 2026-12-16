//go:build windows

package guard

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
)

func TestWindowsSecurityRules(t *testing.T) {
	if !IsSecretEnvFile(".ENV") ||
		!IsSecretEnvFile(".Env.Local") ||
		IsSecretEnvFile(".ENV.EXAMPLE") {
		t.Fatal("unexpected Windows IsSecretEnvFile classification")
	}

	winWS := `C:\Users\Alice\Repo`
	for _, p := range []string{
		`c:\users\alice\repo\.GIT\config`,
		`/c/users/alice/repo/.Agents/rules/a.md`,
		`.BARE\HEAD`,
	} {
		if !IsProtectedPath(p, winWS) {
			t.Errorf("IsProtectedPath(%q, %q) = false, want true", p, winWS)
		}
	}

	winEnv := func(k string) string {
		switch strings.ToUpper(k) {
		case "SYSTEMROOT":
			return `C:\Windows`
		case "PROGRAMDATA":
			return `C:\ProgramData`
		case "SYSTEMDRIVE":
			return `C:`
		case "APPDATA":
			return `C:\Users\Alice\AppData\Roaming`
		case "LOCALAPPDATA":
			return `C:\Users\Alice\AppData\Local`
		default:
			return ""
		}
	}
	winHome := `C:\Users\Alice`

	sensitive := []string{
		`c:\windows\system32\drivers\etc\hosts`,
		`/c/Windows/System32/cmd.exe`,
		`C:\PROGRAMDATA\Microsoft\config.json`,
		`C:\Users\Default\NTUSER.DAT`,
		`C:\Users\Alice\AppData\Roaming\Microsoft\Protect\key`,
		`c:\users\alice\appdata\local\microsoft\credentials\cred`,
		`C:\Users\Alice\AppData\Roaming\Microsoft\Credentials\cred`,
		`C:\Users\Alice\AppData\Local\Microsoft\Vault\vault.vcrd`,
		`/c/Users/Alice/.SSH/id_rsa`,
		`~\.AWS\credentials`,
	}

	for _, p := range sensitive {
		if !isSensitivePath(p, winHome, winEnv) {
			t.Errorf("isSensitivePath(%q) = false, want true", p)
		}
	}

	if isSensitivePath("/dev/null", winHome, winEnv) {
		t.Error("expected /dev/null not to be sensitive on Windows")
	}

	cfg := PathConfig{
		WorkspaceDir: winWS,
		HomeDir:      winHome,
	}

	if _, safety := evaluatePathWithConfig(
		"/c/Users/Alice/.ssh/id_rsa",
		api.ActionRead,
		cfg,
		winEnv,
	); safety != api.SafetyUnsafe {
		t.Errorf("MSYS ~/.ssh read classified %s, want SafetyUnsafe", safety)
	}

	if _, safety := evaluatePathWithConfig(
		"/c/users/alice/repo/WORKSPACE.MD",
		api.ActionWrite,
		cfg,
		winEnv,
	); safety != api.SafetyUnsafe {
		t.Errorf("MSYS WORKSPACE.MD write classified %s, want SafetyUnsafe", safety)
	}

	if _, safety := evaluatePathWithConfig("src/main.go", api.ActionWrite, cfg, winEnv); safety != api.SafetySafe {
		t.Errorf("workspace relative write classified %s, want SafetySafe", safety)
	}

	if !pathsEqual(`C:\Repo\WORKSPACE.MD`, `c:\repo\workspace.md`) {
		t.Error("expected pathsEqual to compare case-insensitively on Windows")
	}
}
