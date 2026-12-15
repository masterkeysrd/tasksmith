package gateway

import (
	"context"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/profile"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
)

type providerInstance struct {
	manager          *auth.Manager
	cfg              ProviderConfig
	cleanup          func()
	llmProv          llm.Provider
	decisionProv     decision.Provider
	embeddingProv    embedding.Provider
	profileDiscovery *profileDiscovery
	authErr          error
	warning          string
	quotaCapable     bool
	credRevision     string
	llmMiddlewares   []llm.Middleware
	sanitizeProfile  func(profile.Profile) profile.Profile
}

func (inst *providerInstance) isOAuth() bool {
	return (inst.cfg.Auth != nil && inst.cfg.Auth.Scheme() == auth.TypeOAuth2) || inst.manager.HasOAuth(inst.cfg.Type)
}

func (inst *providerInstance) clients() [3]any {
	return [3]any{inst.llmProv, inst.decisionProv, inst.embeddingProv}
}

func initProvider(
	ctx context.Context,
	cfg ProviderConfig,
	env map[string]string,
	manager *auth.Manager,
) (*providerInstance, error) {
	p, err := providers.Open(ctx, providers.Spec{
		Manager:  manager,
		Name:     cfg.Name,
		Type:     cfg.Type,
		Endpoint: cfg.Endpoint,
		Auth:     cfg.Auth,
		Headers:  cfg.Headers,
		Config:   cfg.Config,
		Env:      env,
	})
	if err != nil {
		return nil, err
	}

	inst := &providerInstance{
		manager:         manager,
		cfg:             cfg,
		llmProv:         p.LLM,
		decisionProv:    p.Decision,
		embeddingProv:   p.Embedding,
		llmMiddlewares:  p.LLMMiddlewares,
		sanitizeProfile: p.SanitizeProfile,
		credRevision:    p.CredRevision,
		authErr:         p.AuthErr,
		warning:         p.Warning,
		quotaCapable:    p.QuotaCapable,
		cleanup:         p.Cleanup,
	}
	if p.ModelLister != nil {
		inst.profileDiscovery = &profileDiscovery{lister: p.ModelLister}
	}

	return inst, nil
}

func (c ProviderConfig) ref() auth.ProviderRef { return auth.ProviderRef{Name: c.Name, Type: c.Type} }
