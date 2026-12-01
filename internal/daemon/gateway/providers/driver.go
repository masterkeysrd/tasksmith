package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/internal/core/netutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

type Spec struct {
	Name     string
	Type     string
	Endpoint string
	Auth     *auth.Config
	Headers  map[string]string
	Config   map[string]any
	Env      map[string]string
}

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
	Cleanup         func()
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

func Open(ctx context.Context, spec Spec) (*Instance, error) {
	spec.Type = strings.TrimSpace(spec.Type)
	if spec.Type == "" {
		return nil, fmt.Errorf("%w: provider %q is missing a type", ErrInvalidConfig, spec.Name)
	}

	driver, ok := drivers[spec.Type]
	if !ok {
		return nil, fmt.Errorf("%w: unknown provider type %q", ErrInvalidConfig, spec.Type)
	}

	switch spec.Auth.Scheme() {
	case auth.TypeBearer, auth.TypeAPIKey, auth.TypeBasic, auth.TypeNone, auth.TypeOAuth2:
	default:
		return nil, fmt.Errorf(
			"%w: provider %q has unknown auth type %q (expected bearer, api-key, basic, none, or oauth2)",
			ErrInvalidConfig,
			spec.Name,
			spec.Auth.Type,
		)
	}

	return driver(ctx, spec)
}

func (inst *Instance) httpClient(spec Spec, sdkHeaders []string) (*http.Client, string) {
	if spec.Auth.Scheme() == auth.TypeOAuth2 || auth.HasOAuth(spec.Type) {
		inst.CredRevision = auth.CredentialRevision(spec.Type, spec.Name)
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

type browserClient interface {
	llm.Provider
	llm.ModelLister
}

func (inst *Instance) finishBrowser(spec Spec, client browserClient, err error) (*Instance, error) {
	if err == nil && inst.CredRevision != auth.CredentialRevision(spec.Type, spec.Name) {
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
