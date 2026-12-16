package providers

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func fakeSubscriptionBinary(t *testing.T, binary string) {
	t.Helper()

	bin := t.TempDir()
	testutils.LinkTestExecutable(t, bin, binary)
	t.Setenv("PATH", bin)
}

func TestClaudeRuntimeIsolatesEnvironment(t *testing.T) {
	fakeSubscriptionBinary(t, "claude")
	t.Setenv("ANTHROPIC_API_KEY", "api-key-not-for-cli")
	t.Setenv("GH_TOKEN", "github-token-not-for-cli")
	t.Setenv("TASKSMITH_PRIVATE", "daemon-only")
	t.Setenv("CLAUDE_CONFIG_DIR", "host-profile-not-for-cli")
	t.Setenv("LANG", "test'locale")
	profileDir := filepath.Join(t.TempDir(), "profile with 'quotes'")

	cli, err := newClaudeCLI(profileDir)
	if err != nil {
		t.Fatal(err)
	}

	runtime := claudeRuntime(cli)
	if runtime.Path != cli.Executable || runtime.ConfigDir != profileDir || runtime.SourceAuthDir != "" ||
		runtime.Env == nil {
		t.Fatal("Claude runtime does not use the isolated executable, profile, and environment")
	}

	if want := []string{
		"--setting-sources",
		"",
		"--strict-mcp-config",
		"--no-chrome",
	}; !slices.Equal(
		runtime.Args,
		want,
	) {
		t.Fatalf("Claude runtime args = %q, want %q", runtime.Args, want)
	}
	argument := "literal argument with 'quotes'"
	cmd := exec.CommandContext(t.Context(), runtime.Path, append(runtime.Args, argument)...)
	cmd.Dir = runtime.WorkingDirectory
	cmd.Env = runtime.Env

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("launch Claude fixture: %v: %s", err, out)
	}

	workingDir, err := filepath.EvalSymlinks(cli.WorkDir)
	if err != nil {
		t.Fatal(err)
	}

	gotLines := strings.Split(string(out), "\n")
	if len(gotLines) > 0 && gotLines[0] != "" {
		if resolved, resolveErr := filepath.EvalSymlinks(gotLines[0]); resolveErr == nil {
			gotLines[0] = resolved
		}
	}

	want := strings.Join([]string{workingDir, argument, "", "", "", profileDir, "test'locale", ""}, "\n")
	if got := strings.Join(gotLines, "\n"); got != want {
		t.Fatalf("Claude fixture output = %q, want %q", got, want)
	}
}

func TestCopilotLaunchDisablesHostKeyring(t *testing.T) {
	fakeSubscriptionBinary(t, "copilot")
	t.Setenv("COPILOT_DISABLE_KEYTAR", "0")
	t.Setenv("GH_TOKEN", "fixture-host-token")

	cli, err := newCopilotCLI(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := copilotLogin(t.Context(), cli); err != nil {
		t.Fatalf("login inherited the host keyring or token: %v", err)
	}
	runtime := copilotRuntime(cli)
	cmd := exec.CommandContext(t.Context(), runtime.Path, runtime.Args...)
	cmd.Env = runtime.Env

	cmd.Dir = runtime.WorkingDirectory
	if err := cmd.Run(); err != nil {
		t.Fatalf("inference inherited the host keyring or token: %v", err)
	}
}

func TestCopilotProfileEnablesFileTokenStore(t *testing.T) {
	fakeSubscriptionBinary(t, "copilot")

	profileDir := t.TempDir()
	settingsPath := filepath.Join(profileDir, "settings.json")

	err := os.WriteFile(settingsPath, []byte(`{"theme":"dark","storeTokenPlaintext":false}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := newCopilotCLI(profileDir); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}

	if settings["storeTokenPlaintext"] != true || settings["theme"] != "dark" {
		t.Fatalf("profile settings = %v, want storeTokenPlaintext enabled and theme kept", settings)
	}

	if err := os.WriteFile(settingsPath, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := newCopilotCLI(profileDir); err == nil {
		t.Fatal("malformed profile settings were silently replaced")
	}
}

func TestLinkMacOSKeychains(t *testing.T) {
	hostHome := t.TempDir()
	isolatedHome := t.TempDir()

	if err := linkMacOSKeychains(hostHome, isolatedHome); err != nil {
		t.Fatalf("missing host keychains dir returned error: %v", err)
	}

	dst := filepath.Join(isolatedHome, "Library", "Keychains")
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatalf("expected no keychain link when host has no Library/Keychains, got %v", err)
	}

	hostKeychains := filepath.Join(hostHome, "Library", "Keychains")
	if err := os.MkdirAll(hostKeychains, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := linkMacOSKeychains(hostHome, isolatedHome); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}

		t.Fatalf("linkMacOSKeychains: %v", err)
	}

	target, err := os.Readlink(dst)
	if err != nil || target != hostKeychains {
		t.Fatalf("symlink target = %q (%v), want %q", target, err, hostKeychains)
	}

	if err := linkMacOSKeychains(hostHome, isolatedHome); err != nil {
		t.Fatalf("repeat linkMacOSKeychains: %v", err)
	}

	staleTarget := t.TempDir()
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(staleTarget, dst); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}
		t.Fatal(err)
	}

	if err := linkMacOSKeychains(hostHome, isolatedHome); err != nil {
		t.Fatalf("replace stale keychain link: %v", err)
	}

	target, err = os.Readlink(dst)
	if err != nil || target != hostKeychains {
		t.Fatalf("replaced symlink target = %q (%v), want %q", target, err, hostKeychains)
	}
}

func TestNewClaudeCLILinksMacOSKeychains(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS keychain symlink is darwin-only")
	}

	fakeSubscriptionBinary(t, "claude")

	hostHome := t.TempDir()
	hostKeychains := filepath.Join(hostHome, "Library", "Keychains")

	if err := os.MkdirAll(hostKeychains, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", hostHome)

	profileDir := t.TempDir()

	cli, err := newClaudeCLI(profileDir)
	if err != nil {
		t.Fatalf("newClaudeCLI: %v", err)
	}

	wantHome := filepath.Join(profileDir, "home")
	if cli.HomeDir != wantHome {
		t.Fatalf("HomeDir = %q, want %q", cli.HomeDir, wantHome)
	}

	if !slices.Contains(cli.Env, "HOME="+wantHome) {
		t.Fatalf("Env %v missing isolated HOME=%s", cli.Env, wantHome)
	}

	target, err := os.Readlink(filepath.Join(cli.HomeDir, "Library", "Keychains"))
	if err != nil || target != hostKeychains {
		t.Fatalf("keychain link target = %q (%v), want %q", target, err, hostKeychains)
	}
}
