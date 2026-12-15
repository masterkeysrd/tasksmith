package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/masterkeysrd/loom/llm"
	loomcopilot "github.com/masterkeysrd/loom/providers/copilot"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
)

const GitHubCopilotName = "github-copilot"

func newCopilotCLI(dir string) (auth.VendorCLI, error) {
	cli, err := auth.NewVendorCLI(
		"copilot",
		"COPILOT_HOME",
		dir,
		"COPILOT_DISABLE_KEYTAR=1",
		"COPILOT_PLUGIN_DIR_ONLY=true",
		"USE_TGREP=false",
	)
	if err != nil {
		return auth.VendorCLI{}, err
	}

	if err := enableCopilotProfileTokenStore(dir); err != nil {
		return auth.VendorCLI{}, err
	}

	return cli, nil
}

// enableCopilotProfileTokenStore opts the isolated profile into file-based
// token storage. Keytar is disabled and login runs without a TTY, so without
// this setting the CLI finishes OAuth but refuses to persist the token.
func enableCopilotProfileTokenStore(dir string) error {
	path := filepath.Join(dir, "settings.json")
	settings := map[string]any{}

	data, err := fsutils.ReadRegularFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read GitHub Copilot profile settings: %w", err)
	default:
		if err := json.Unmarshal(data, &settings); err != nil || settings == nil {
			return errors.New("GitHub Copilot profile settings.json is not a JSON object")
		}
	}

	if enabled, ok := settings["storeTokenPlaintext"].(bool); ok && enabled {
		return nil
	}

	settings["storeTokenPlaintext"] = true
	if err := fsutils.WriteJSONAtomic(path, settings, 0o600); err != nil {
		return fmt.Errorf("write GitHub Copilot profile settings: %w", err)
	}

	return nil
}

func newCopilotDriver(dir auth.CredentialsDir) auth.BrowserOAuthDriver {
	return cliDriver[*loomcopilot.Provider]{auth.NewCLISessionStore(auth.CLISessionConfig[*loomcopilot.Provider]{
		CredentialsDir: dir,
		Provider:       GitHubCopilotName,
		Label:          "Continue with GitHub",
		NewCLI:         newCopilotCLI,
		Login:          copilotLoginCompatible,
		Account:        copilotAccount,
		Logout:         copilotLogout,
		Build:          newCopilotBackend,
	})}
}

func copilotRuntime(cli auth.VendorCLI) copilot.SpawnedStdioConnection {
	return copilot.SpawnedStdioConnection{
		Path: cli.Executable,
		Args: []string{
			"--disable-builtin-mcps",
			"--no-custom-instructions",
			"--no-bash-env",
			"--sync-session=off",
		},
		Env:              cli.Env,
		BaseDirectory:    cli.ProfileDir,
		WorkingDirectory: cli.WorkDir,
	}
}

func newCopilotBackend(cli auth.VendorCLI) (*loomcopilot.Provider, error) {
	return loomcopilot.NewProvider(&loomcopilot.Config{
		Connection: copilotRuntime(cli), WorkingDir: cli.WorkDir,
		ClientMode: copilot.ModeEmpty, ClientName: "TaskSmith", LogLevel: "error",
	})
}

func copilotLoginCompatible(ctx context.Context, cli auth.VendorCLI) error {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	client, err := startCopilotAuthClient(probeCtx, cli)
	cancel()

	if err != nil {
		return err
	}
	client.ForceStop()

	return copilotLogin(ctx, cli)
}

var copilotLoginCommand = vendorLogin{"GitHub Copilot", []string{"--no-auto-update", "login", "--web-flow"}}

func copilotLogin(ctx context.Context, cli auth.VendorCLI) error {
	return copilotLoginCommand.login(ctx, cli)
}

func copilotAccount(ctx context.Context, cli auth.VendorCLI) (string, bool, error) {
	client, err := startCopilotAuthClient(ctx, cli)
	if err != nil {
		return "", false, err
	}
	defer client.ForceStop()
	account, _, err := readCopilotAccount(ctx, client)

	return account, account != "", err
}

func copilotLogout(ctx context.Context, cli auth.VendorCLI) (bool, error) {
	client, err := startCopilotAuthClient(ctx, cli)
	if err != nil {
		return false, err
	}
	defer client.ForceStop()

	_, identity, err := readCopilotAccount(ctx, client)
	if err != nil || identity == nil {
		return false, err
	}

	if _, err := client.RPC.Account.Logout(ctx, &rpc.AccountLogoutRequest{AuthInfo: identity}); err != nil {
		return false, auth.VendorAuthError(ctx, "GitHub Copilot", "logout")
	}

	return true, nil
}

func startCopilotAuthClient(ctx context.Context, cli auth.VendorCLI) (*copilot.Client, error) {
	client := copilot.NewClient(&copilot.ClientOptions{
		Runtime:       copilotRuntime(cli),
		Observability: copilot.ClientObservabilityOptions{LogLevel: "none"},
		Mode:          copilot.ModeEmpty,
	})
	if err := client.Start(ctx); err != nil {
		client.ForceStop()

		if err := ctx.Err(); err != nil {
			return nil, err
		}

		return nil, errors.New(
			"GitHub Copilot auth runtime failed to start; check that the installed Copilot CLI is " +
				"compatible with the TaskSmith SDK",
		)
	}

	return client, nil
}

var copilotLoginPattern = regexp.MustCompile(`^[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*(?:_[A-Za-z0-9]+)?$`)

func readCopilotAccount(ctx context.Context, client *copilot.Client) (string, rpc.AuthInfo, error) {
	status, err := client.GetAuthStatus(ctx)
	if err != nil {
		return "", nil, auth.VendorAuthError(ctx, "GitHub Copilot", "auth status")
	}

	return parseCopilotAccount(*status)
}

func parseCopilotAccount(status copilot.GetAuthStatusResponse) (string, rpc.AuthInfo, error) {
	if !status.IsAuthenticated {
		return "", nil, nil
	}

	if status.AuthType == nil {
		return "", nil, errors.New("GitHub Copilot returned an invalid authentication type")
	}

	kind := rpc.AuthInfoType(*status.AuthType)
	if kind != rpc.AuthInfoTypeUser && kind != rpc.AuthInfoTypeAccount {
		return "", nil, nil
	}

	if status.Login == nil || len(*status.Login) > 39 || !copilotLoginPattern.MatchString(*status.Login) {
		return "", nil, errors.New("GitHub Copilot returned an invalid account login")
	}

	if status.Host == nil || !validCopilotAccountHost(*status.Host) {
		return "", nil, errors.New("GitHub Copilot returned an invalid account host")
	}

	login, host := *status.Login, *status.Host
	if kind == rpc.AuthInfoTypeAccount {
		return login, rpc.AccountAuthInfo{Host: host, Login: login}, nil
	}

	return login, rpc.UserAuthInfo{Host: host, Login: login}, nil
}

func validCopilotAccountHost(host string) bool {
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	u, err := url.Parse(host)

	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

func openCopilot(_ context.Context, spec Spec) (*Instance, error) {
	inst := &Instance{
		CredRevision:    spec.Manager.CredentialRevision(spec.ref()),
		SanitizeProfile: subscriptionProfile,
		QuotaCapable:    true,
		LLMMiddlewares:  []llm.Middleware{copilotSessionMiddleware()},
	}

	return inst.openBrowser(spec, GitHubCopilotName)
}

func copilotSessionMiddleware() llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if req == nil {
				return next(ctx, nil)
			}

			extensions := make(map[string]llm.Extension, len(req.Extensions)+1)
			maps.Copy(extensions, req.Extensions)

			var sess loomcopilot.Session

			switch v := extensions[loomcopilot.SessionExtensionID].(type) {
			case loomcopilot.Session:
				sess = v
			case *loomcopilot.Session:
				if v != nil {
					sess = *v
				}
			}

			sess.SkipLargeOutputProcessing = true
			extensions[loomcopilot.SessionExtensionID] = sess

			reqCopy := *req
			reqCopy.Extensions = extensions

			return next(ctx, &reqCopy)
		}
	}
}
