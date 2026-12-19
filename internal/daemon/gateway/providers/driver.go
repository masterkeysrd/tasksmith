package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/profile"
	tsapi "github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/netutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
)

type Spec struct {
	Manager  *auth.Manager
	Name     string
	Type     string
	Endpoint string
	Auth     *auth.Config
	Headers  map[string]string
	Config   map[string]any
	Env      map[string]string
}

func (s Spec) ref() auth.ProviderRef { return auth.ProviderRef{Name: s.Name, Type: s.Type} }

func (s Spec) hasOverrides() bool {
	return s.Endpoint != "" || len(s.Headers) != 0 || len(s.Config) != 0
}

type Instance struct {
	LLM             llm.Provider
	Decision        decision.Provider
	Embedding       embedding.Provider
	ModelLister     llm.ModelLister
	LLMMiddlewares  []llm.Middleware
	SanitizeProfile func(profile.Profile) profile.Profile
	CredRevision    string
	AuthErr         error
	Warning         string
	QuotaCapable    bool
	Cleanup         func()
}

// SupportsQuota reports whether providerType is backed by a subscription/quota
// driver capable of reporting quota windows.
func SupportsQuota(providerType string) bool {
	switch strings.TrimSpace(providerType) {
	case "antigravity", ClaudeCodeName, GitHubCopilotName:
		return true
	default:
		return false
	}
}

var drivers = map[string]func(context.Context, Spec) (*Instance, error){
	"openai":          openOpenAI,
	"anthropic":       openAnthropic,
	"antigravity":     openAntigravity,
	"ollama":          openOllama,
	"typesafe":        openTypeSafe,
	"genai":           openGenAI,
	"google-genai":    openGenAI,
	"gemini":          openGenAI,
	ClaudeCodeName:    openClaudeCode,
	CodexName:         openCodex,
	GitHubCopilotName: openCopilot,
}

func ValidateSpec(spec Spec) error {
	kind := strings.TrimSpace(spec.Type)
	if kind == "" {
		return fmt.Errorf("%w: provider %q is missing a type", ErrInvalidConfig, spec.Name)
	}

	if _, ok := drivers[kind]; !ok {
		return fmt.Errorf("%w: unknown provider type %q", ErrInvalidConfig, kind)
	}

	if err := spec.Auth.Validate(); err != nil {
		return fmt.Errorf("%w: provider %q: %w", ErrInvalidConfig, spec.Name, err)
	}

	for _, identity := range []string{spec.Name, kind} {
		switch identity {
		case ClaudeCodeName, CodexName, GitHubCopilotName:
			return requireBrowserOAuth(identity, spec.Name, spec.Auth, kind != identity || spec.hasOverrides())
		}
	}

	return nil
}

func Open(ctx context.Context, spec Spec) (*Instance, error) {
	spec.Type = strings.TrimSpace(spec.Type)
	if err := ValidateSpec(spec); err != nil {
		return nil, err
	}

	if spec.Manager == nil {
		return nil, fmt.Errorf("%w: provider %q is missing an auth manager", ErrInvalidConfig, spec.Name)
	}

	return drivers[spec.Type](ctx, spec)
}

func (inst *Instance) httpClient(spec Spec, sdkHeaders []string) (*http.Client, string) {
	if spec.Auth.Scheme() == auth.TypeOAuth2 || spec.Manager.HasOAuth(spec.Type) {
		inst.CredRevision = spec.Manager.CredentialRevision(spec.ref())
	}

	token, err := auth.ResolveCredential(spec.Auth, spec.Env)
	if err != nil {
		if errors.Is(err, auth.ErrMissingCredential) && spec.Auth != nil && spec.Auth.Token != nil &&
			spec.Auth.Token.Env != "" {
			key := spec.Auth.Token.Env
			inst.AuthErr = fmt.Errorf(
				"%w: provider %q requires environment variable %q",
				auth.ErrMissingCredential,
				spec.Name,
				key,
			)
			inst.Warning = fmt.Sprintf("provider %q: missing required environment variable %q", spec.Name, key)
		} else {
			inst.AuthErr = fmt.Errorf("provider %q auth error: %w", spec.Name, err)
			inst.Warning = inst.AuthErr.Error()
		}

		return nil, ""
	}

	if token != "" {
		inst.CredRevision = auth.SecretRevision(token)
	}

	base := http.DefaultTransport
	if transport, ok := base.(*http.Transport); ok {
		cloned := transport.Clone()
		inst.Cleanup = cloned.CloseIdleConnections
		base = cloned
	}

	return &http.Client{
		Transport:     auth.BuildHTTPTransport(base, spec.Auth, token, spec.Headers, sdkHeaders),
		CheckRedirect: netutils.CheckSameOriginRedirect,
	}, token
}

func (inst *Instance) openBrowser(spec Spec, kind string) (*Instance, error) {
	lease, err := spec.Manager.OpenBrowserClient(kind)
	inst.Cleanup = lease.Release
	client := lease.Client

	if err == nil && inst.CredRevision != spec.Manager.CredentialRevision(spec.ref()) {
		err = fmt.Errorf("%w: registration changed while initializing %q", auth.ErrMissingCredential, spec.Name)
	}

	if err != nil {
		if inst.Cleanup != nil {
			inst.Cleanup()
			inst.Cleanup = nil
		}

		if errors.Is(err, ErrInvalidConfig) {
			return nil, err
		}
		inst.AuthErr = err
		inst.Warning = err.Error()

		return inst, nil
	}
	inst.LLM = client
	inst.ModelLister = client

	return inst, nil
}

func subscriptionProfile(p profile.Profile) profile.Profile {
	p.Pricing = profile.Pricing{}
	p.Capabilities.Decision = false
	p.Capabilities.Embedding = false

	return p
}

func getMapValue(m map[string]any, camel, snake string) (any, bool) {
	if v, ok := m[camel]; ok {
		return v, true
	}
	v, ok := m[snake]

	return v, ok
}

func NewAuthManager(cfg auth.ManagerConfig) *auth.Manager {
	oauthDrivers := map[string]auth.OAuthDriver{"antigravity": antigravityOAuthDriver{}}
	maps.Copy(oauthDrivers, cfg.OAuthDrivers)
	cfg.OAuthDrivers = oauthDrivers
	drivers := map[string]auth.BrowserOAuthDriver{
		ClaudeCodeName:    newClaudeCodeDriver(cfg.CredentialsDir),
		GitHubCopilotName: newCopilotDriver(cfg.CredentialsDir),
		CodexName:         newCodexDriver(cfg.CredentialsDir),
	}
	maps.Copy(drivers, cfg.BrowserDrivers)
	cfg.BrowserDrivers = drivers

	return auth.NewManager(cfg)
}

type cliDriver[C interface {
	auth.BrowserClient
	io.Closer
}] struct{ *auth.CLISessionStore[C] }

func (d cliDriver[C]) OpenClient() (auth.BrowserLease, error) {
	client, err := d.SharedRuntime()
	if err != nil {
		return auth.BrowserLease{}, err
	}

	return auth.BrowserLease{Client: client}, nil
}

func titleCacheOverride(ext llm.Extension) llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			sc, _ := scope.From(ctx)
			if sc.Purpose == tsapi.PurposeTitle {
				if _, exists := req.Extensions[ext.ExtensionID()]; !exists {
					req = withExtension(req, ext)
				}
			}

			return next(ctx, req)
		}
	}
}

func withExtension(req *llm.Request, ext llm.Extension) *llm.Request {
	cloned := *req
	cloned.Extensions = maps.Clone(req.Extensions)
	llm.WithExtensionOption(ext)(&cloned)

	return &cloned
}
