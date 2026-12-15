package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	loomclaudecode "github.com/masterkeysrd/loom/providers/claudecode"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

const ClaudeCodeName = "claudecode"

func newClaudeCLI(dir string) (auth.VendorCLI, error) {
	cli, err := auth.NewVendorCLI("claude", "CLAUDE_CONFIG_DIR", dir)
	if err != nil {
		return auth.VendorCLI{}, err
	}

	if err := linkHostKeychains(cli.HomeDir); err != nil {
		return auth.VendorCLI{}, err
	}

	return cli, nil
}

func linkHostKeychains(isolatedHome string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}

	hostHome, err := os.UserHomeDir()
	if err != nil || hostHome == "" {
		return nil
	}

	return linkMacOSKeychains(hostHome, isolatedHome)
}

func linkMacOSKeychains(hostHome, isolatedHome string) error {
	if filepath.Clean(hostHome) == filepath.Clean(isolatedHome) {
		return nil
	}

	src := filepath.Join(hostHome, "Library", "Keychains")

	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return nil
	}

	return fsutils.EnsureSymlink(src, filepath.Join(isolatedHome, "Library", "Keychains"), 0o700)
}

func newClaudeCodeDriver(dir auth.CredentialsDir) auth.BrowserOAuthDriver {
	return cliDriver[*loomclaudecode.Provider]{auth.NewCLISessionStore(auth.CLISessionConfig[*loomclaudecode.Provider]{
		CredentialsDir: dir,
		Provider:       ClaudeCodeName,
		Label:          "Continue with Claude",
		NewCLI:         newClaudeCLI,
		Login:          claudeLoginCommand.login,
		Account:        claudeAccount,
		Logout:         claudeLogout,
		Build:          newClaudeBackend,
	})}
}

func claudeRuntime(cli auth.VendorCLI) loomclaudecode.SpawnedStdio {
	return loomclaudecode.SpawnedStdio{
		Path:             cli.Executable,
		Args:             []string{"--setting-sources", "", "--strict-mcp-config", "--no-chrome"},
		Env:              cli.Env,
		WorkingDirectory: cli.WorkDir,
		ConfigDir:        cli.ProfileDir,
	}
}

const claudeTraceEnv = "TASKSMITH_CLAUDECODE_TRACE"

func claudeTraceWriter() (io.Writer, error) {
	path := os.Getenv(claudeTraceEnv)
	if path == "" {
		return nil, nil
	}

	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s trace file: %w", claudeTraceEnv, err)
	}

	return file, nil
}

func newClaudeBackend(cli auth.VendorCLI) (*loomclaudecode.Provider, error) {
	trace, err := claudeTraceWriter()
	if err != nil {
		return nil, err
	}

	return loomclaudecode.NewProvider(&loomclaudecode.Config{
		Runtime:       claudeRuntime(cli),
		Session:       loomclaudecode.SessionOptions{PermissionMode: "default"},
		Observability: loomclaudecode.ObservabilityOptions{TraceWriter: trace},
	})
}

type claudeAuthStatus struct {
	LoggedIn    *bool  `json:"loggedIn"`
	AuthMethod  string `json:"authMethod"`
	APIProvider string `json:"apiProvider"`
	Email       string `json:"email"`
}

func (s claudeAuthStatus) subscription() bool {
	return s.LoggedIn != nil && *s.LoggedIn && s.AuthMethod == "claude.ai" && s.APIProvider == "firstParty"
}

type vendorLogin struct {
	name string
	args []string
}

var claudeLoginCommand = vendorLogin{"Claude Code", []string{"auth", "login", "--claudeai"}}

func (login vendorLogin) login(ctx context.Context, cli auth.VendorCLI) error {
	return login.run(ctx, cli, (*exec.Cmd).Run)
}

func (login vendorLogin) run(ctx context.Context, cli auth.VendorCLI, run func(*exec.Cmd) error) error {
	if err := run(cli.Command(ctx, login.args...)); err != nil {
		return auth.VendorAuthError(ctx, login.name, "login")
	}

	return nil
}

func claudeAccount(ctx context.Context, cli auth.VendorCLI) (string, bool, error) {
	return claudeAccountWithOutput(ctx, cli, (*exec.Cmd).Output)
}

func claudeAccountWithOutput(
	ctx context.Context, cli auth.VendorCLI, output func(*exec.Cmd) ([]byte, error),
) (string, bool, error) {
	status, err := readClaudeAuthStatus(ctx, cli, output)
	if err != nil || !status.subscription() {
		return "", false, err
	}

	address, err := mail.ParseAddress(status.Email)
	if err != nil || len(status.Email) > 254 || address.Name != "" || address.Address != status.Email ||
		strings.ContainsFunc(status.Email, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return "", false, errors.New("invalid account email returned by Claude Code")
	}

	return status.Email, true, nil
}

func claudeLogout(ctx context.Context, cli auth.VendorCLI) (bool, error) {
	status, err := readClaudeAuthStatus(ctx, cli, (*exec.Cmd).Output)
	if err != nil || !status.subscription() {
		return false, err
	}

	if err := cli.Command(ctx, "auth", "logout").Run(); err != nil {
		return false, auth.VendorAuthError(ctx, "Claude Code", "logout")
	}

	return true, nil
}

func readClaudeAuthStatus(
	ctx context.Context, cli auth.VendorCLI, run func(*exec.Cmd) ([]byte, error),
) (claudeAuthStatus, error) {
	output, err := run(cli.Command(ctx, "auth", "status", "--json"))
	if err != nil {
		var exit interface{ ExitCode() int }
		if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return claudeAuthStatus{}, auth.VendorAuthError(ctx, "Claude Code", "auth status")
		}
	}

	return parseClaudeAuthStatus(output, err != nil)
}

func parseClaudeAuthStatus(output []byte, signedOutExit bool) (claudeAuthStatus, error) {
	var status claudeAuthStatus
	if err := json.Unmarshal(output, &status); err != nil || status.LoggedIn == nil ||
		status.AuthMethod == "" || status.APIProvider == "" || *status.LoggedIn == signedOutExit {
		return claudeAuthStatus{}, errors.New("invalid auth status returned by Claude Code")
	}

	return status, nil
}

func openClaudeCode(_ context.Context, spec Spec) (*Instance, error) {
	inst := &Instance{
		CredRevision:    spec.Manager.CredentialRevision(spec.ref()),
		SanitizeProfile: subscriptionProfile,
		QuotaCapable:    true,
	}

	return inst.openBrowser(spec, ClaudeCodeName)
}
