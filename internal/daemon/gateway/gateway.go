package gateway

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	loomauth "github.com/masterkeysrd/loom/auth"
	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
)

type options struct {
	manager         *auth.Manager
	owned           bool
	metrics         metrics.Recorder
	authObserver    AuthObserver
	authObserverSet bool
}

type Option func(*options)

func WithMetrics(rec metrics.Recorder) Option {
	return func(o *options) { o.metrics = rec }
}

func WithAuthObserver(obs AuthObserver) Option {
	return func(o *options) {
		o.authObserver = obs
		o.authObserverSet = true
	}
}

func WithAuthManager(manager *auth.Manager) Option {
	return func(o *options) { o.manager = manager }
}

func resolveOptions(opts []Option) options {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	if o.manager == nil {
		o.manager = providers.NewAuthManager(auth.ManagerConfig{})
		o.owned = true
	}

	if !o.authObserverSet {
		o.authObserver = o.manager
	}

	return o
}

type gatewayImpl struct {
	ownedManager *auth.Manager
	metrics      metrics.Recorder
	authObserver AuthObserver
	cfg          Config
	providers    map[string]*providerInstance
	bgCancel     context.CancelFunc
	mu           sync.RWMutex
	closed       bool
}

// New constructs and initializes a new Gateway from the provided configuration.
func New(ctx context.Context, cfg Config, opts ...Option) (Gateway, error) {
	return newGateway(ctx, cfg, resolveOptions(opts))
}

func newGateway(ctx context.Context, cfg Config, o options) (Gateway, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	// Providers outlive the caller's request context (e.g. a cached GatewayPool
	// entry initialized during an HTTP call), so long-lived background helpers
	// such as OAuth token refreshers bind to a gateway-owned lifecycle context.
	bgCtx, bgCancel := context.WithCancel(context.Background())
	instances := make(map[string]*providerInstance, len(cfg.Providers))

	for _, pCfg := range cfg.Providers {
		inst, err := initProvider(bgCtx, pCfg, cfg.Env, o.manager)
		if err != nil {
			inst = &providerInstance{
				manager:      o.manager,
				cfg:          pCfg,
				authErr:      err,
				quotaCapable: providers.SupportsQuota(pCfg.Type),
				warning:      fmt.Sprintf("provider %q disabled: %v", pCfg.Name, err),
			}
		}
		instances[pCfg.Name] = inst
	}

	var owned *auth.Manager
	if o.owned {
		owned = o.manager
	}

	return &gatewayImpl{
		ownedManager: owned,
		metrics:      o.metrics,
		authObserver: o.authObserver,
		cfg:          cfg,
		providers:    instances,
		bgCancel:     bgCancel,
	}, nil
}

func (g *gatewayImpl) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return nil
	}

	g.closed = true
	if g.bgCancel != nil {
		g.bgCancel()
	}

	for _, provider := range g.providers {
		if provider.cleanup != nil {
			provider.cleanup()
		}
	}

	if g.ownedManager != nil {
		return g.ownedManager.Close()
	}

	return nil
}

func (g *gatewayImpl) ListProviders() []ProviderInfo {
	g.mu.RLock()
	defer g.mu.RUnlock()

	res := make([]ProviderInfo, 0, len(g.cfg.Providers))
	for _, pCfg := range g.cfg.Providers {
		inst, ok := g.providers[pCfg.Name]
		if !ok {
			continue
		}
		res = append(res, ProviderInfo{
			Name:          inst.cfg.Name,
			Type:          inst.cfg.Type,
			Endpoint:      inst.cfg.Endpoint,
			Warning:       inst.warning,
			InvalidConfig: errors.Is(inst.authErr, ErrInvalidConfig),
		})
	}

	return res
}

// Quota projects loom's llm.QuotaProvider onto a TaskSmith catalog model.
// Providers that do not implement QuotaProvider, or that have no quota data
// for the model, yield (nil, nil) rather than an error: quota is optional
// metadata, and a missing answer must not fail the caller's flow.
func (g *gatewayImpl) Quota(ctx context.Context, m models.Model) (*api.ModelQuota, error) {
	g.mu.RLock()

	if g.closed {
		g.mu.RUnlock()
		return nil, ErrGatewayClosed
	}
	inst, ok := g.providers[m.ID.Provider()]
	g.mu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrProviderNotFound, m.ID.Provider())
	}

	if !inst.supportsQuota() {
		return nil, nil
	}

	if inst.authErr != nil {
		return nil, g.quotaFetchError(inst, g.wrapInitAuthError(inst))
	}

	qp, ok := inst.llmProv.(llm.QuotaProvider)
	if !ok || inst.llmProv == nil {
		return nil, nil
	}

	buckets, found, err := qp.GetQuota(ctx, m.ID.Name())
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return nil, ctx.Err()
		}

		return nil, g.quotaFetchError(inst, err)
	}

	if !found || len(buckets) == 0 {
		return nil, nil
	}

	outBuckets := make([]api.QuotaBucket, 0, len(buckets))
	for _, b := range buckets {
		outBuckets = append(outBuckets, toAPIQuotaBucket(b))
	}

	return &api.ModelQuota{
		Model:    string(m.ID),
		Provider: inst.cfg.Name,
		Account:  inst.quotaAccount(),
		Buckets:  outBuckets,
	}, nil
}

func (inst *providerInstance) quotaAccount() string {
	account, _ := inst.manager.Account(inst.cfg.ref())
	return account
}

func (g *gatewayImpl) QuotaSnapshots(ctx context.Context) (*api.QuotaSnapshotResponse, error) {
	g.mu.RLock()

	if g.closed {
		g.mu.RUnlock()
		return nil, ErrGatewayClosed
	}

	type providerEntry struct {
		name string
		inst *providerInstance
	}

	entries := make([]providerEntry, 0, len(g.providers))
	for name, inst := range g.providers {
		if inst == nil || !inst.supportsQuota() {
			continue
		}

		entries = append(entries, providerEntry{name: name, inst: inst})
	}
	g.mu.RUnlock()

	slices.SortFunc(entries, func(a, b providerEntry) int {
		return strings.Compare(a.name, b.name)
	})

	resp := &api.QuotaSnapshotResponse{}

	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if entry.inst.authErr != nil {
			qe := g.classifyQuotaError(entry.inst, g.wrapInitAuthError(entry.inst))
			log.Warn(
				"gateway: quota snapshot unavailable",
				log.String("provider", entry.name),
				log.String("kind", string(qe.Kind)),
				log.String("error", qe.Message),
			)
			resp.Providers = append(resp.Providers, api.ProviderQuotaSnapshot{
				Provider: entry.name,
				Account:  entry.inst.quotaAccount(),
				Error:    &qe,
			})

			continue
		}

		qp, ok := entry.inst.llmProv.(llm.QuotaProvider)
		if !ok || entry.inst.llmProv == nil {
			continue
		}

		snap, err := qp.GetQuotaSnapshot(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}

			qe := g.classifyQuotaError(entry.inst, err)
			log.Warn(
				"gateway: quota snapshot failed",
				log.String("provider", entry.name),
				log.String("kind", string(qe.Kind)),
				log.String("error", qe.Message),
			)
			resp.Providers = append(resp.Providers, api.ProviderQuotaSnapshot{
				Provider: entry.name,
				Account:  entry.inst.quotaAccount(),
				Error:    &qe,
			})

			continue
		}

		if len(snap.Buckets) == 0 && len(snap.Models) == 0 {
			continue
		}

		apiSnap := api.ProviderQuotaSnapshot{
			Provider:    entry.name,
			Account:     entry.inst.quotaAccount(),
			CollectedAt: snap.CollectedAt,
			Buckets:     make(map[string]api.QuotaBucket, len(snap.Buckets)),
			Models:      make(map[string][]string, len(snap.Models)),
		}
		for id, b := range snap.Buckets {
			apiSnap.Buckets[id] = toAPIQuotaBucket(b)
		}

		for modelID, bucketIDs := range snap.Models {
			qualified := modelID
			if !strings.Contains(qualified, "/") {
				qualified = entry.name + "/" + modelID
			}
			apiSnap.Models[qualified] = slices.Clone(bucketIDs)
		}
		resp.Providers = append(resp.Providers, apiSnap)
	}

	return resp, nil
}

func toAPIQuotaBucket(b llm.QuotaBucket) api.QuotaBucket {
	out := api.QuotaBucket{
		ID:                b.ID,
		Scope:             b.Scope,
		Window:            b.Window,
		Unit:              api.QuotaUnit(b.Unit),
		Limit:             b.Limit,
		Used:              b.Used,
		RemainingFraction: b.RemainingFraction,
		Unlimited:         b.Unlimited,
		Overage:           b.Overage,
	}
	if b.ResetAt != nil && !b.ResetAt.IsZero() {
		t := *b.ResetAt
		out.ResetAt = &t
	}

	return out
}

// quotaBilled reports whether calls on this provider should be booked against
// a subscription window: the provider must report quota, and the model must
// carry no per-token price. A priced model that also reports quota is still
// billed per token, so its cost stays meaningful.
func (inst *providerInstance) quotaBilled(m models.Model) bool {
	if inst == nil || inst.authErr != nil || inst.llmProv == nil || m.Pricing != nil {
		return false
	}
	_, ok := inst.llmProv.(llm.QuotaProvider)

	return ok
}

func (inst *providerInstance) supportsQuota() bool {
	if inst == nil {
		return false
	}

	if inst.quotaCapable {
		return true
	}

	if inst.llmProv == nil {
		return false
	}

	_, ok := inst.llmProv.(llm.QuotaProvider)

	return ok
}

// QuotaCapable reports whether the model's provider implements
// [llm.QuotaProvider]. It is a pure capability check and never contacts the
// provider, so it is safe to call while projecting a model catalog.
func (g *gatewayImpl) QuotaCapable(m models.Model) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.closed {
		return false
	}

	inst, ok := g.providers[m.ID.Provider()]
	if !ok {
		return false
	}

	return inst.supportsQuota()
}

func (g *gatewayImpl) LLM(ctx context.Context, m models.Model, cfg llm.ModelConfig) (*llm.Model, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.closed {
		return nil, ErrGatewayClosed
	}

	if !m.ID.Valid() {
		return nil, fmt.Errorf("%w: invalid model ID %q", ErrModelNotFound, m.ID)
	}

	inst, ok := g.providers[m.ID.Provider()]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrProviderNotFound, m.ID.Provider())
	}
	id := m.ID.Name()

	if inst.authErr != nil {
		return nil, g.wrapInitAuthError(inst)
	}

	if inst.llmProv == nil || !m.Capabilities.SupportsCompletion() {
		return nil, fmt.Errorf("%w: model %q does not support completion", ErrUnsupportedCapability, m.ID)
	}

	model, err := llm.NewModel(inst.llmProv, id, &cfg)
	if err != nil {
		return nil, fmt.Errorf("gateway: failed to create llm model: %w", err)
	}
	p := m.Profile()
	model = model.WithProfile(&p)

	model = model.WithMiddleware(errorEnrichingLLMMiddleware(g.quotaReaderFor(m), inst, g.authObserver))
	for _, mw := range inst.llmMiddlewares {
		model = model.WithMiddleware(mw)
	}
	model = model.WithMiddleware(llm.DeferredToolsMiddleware(nil), llm.InlineToolsMiddleware(nil))
	model = model.WithMiddleware(metricsLLMMiddleware(m, g.metrics, inst.quotaBilled(m)))

	return model, nil
}

func (g *gatewayImpl) Decision(ctx context.Context, m models.Model, cfg llm.ModelConfig) (*decision.Model, error) {
	if !m.ID.Valid() {
		return nil, fmt.Errorf("%w: invalid model ID %q", ErrModelNotFound, m.ID)
	}
	g.mu.RLock()

	if g.closed {
		g.mu.RUnlock()
		return nil, ErrGatewayClosed
	}

	inst, ok := g.providers[m.ID.Provider()]
	if !ok {
		g.mu.RUnlock()
		return nil, fmt.Errorf("%w: %q", ErrProviderNotFound, m.ID.Provider())
	}

	if inst.authErr != nil {
		g.mu.RUnlock()
		return nil, g.wrapInitAuthError(inst)
	}
	provider := inst.decisionProv
	g.mu.RUnlock()

	if provider != nil && m.Capabilities.SupportsDecision() {
		decisionCfg := &decision.ModelConfig{Options: cfg.Options}
		if cfg.Extensions != nil {
			decisionCfg.Extensions = make(map[string]decision.Extension, len(cfg.Extensions))
			for key, extension := range cfg.Extensions {
				decisionCfg.Extensions[key] = extension
			}
		}

		model, err := decision.NewModel(provider, m.ID.Name(), decisionCfg)
		if err != nil {
			return nil, fmt.Errorf("gateway: failed to create decision model: %w", err)
		}
		p := m.Profile()

		return model.WithProfile(&p).
			WithMiddleware(
				errorEnrichingDecisionMiddleware(inst, g.authObserver),
				metricsDecisionMiddleware(m, g.metrics, inst.quotaBilled(m)),
			), nil
	}

	completion, err := g.LLM(ctx, m, cfg)
	if err != nil {
		return nil, err
	}

	model, err := decision.NewFromLLM(completion, nil)
	if err != nil {
		return nil, fmt.Errorf("gateway: failed to adapt completion model: %w", err)
	}

	return model.WithMiddleware(errorEnrichingDecisionMiddleware(inst, g.authObserver)), nil
}

func (g *gatewayImpl) Embedding(ctx context.Context, m models.Model) (*embedding.Model, error) {
	if !m.ID.Valid() {
		return nil, fmt.Errorf("%w: invalid model ID %q", ErrModelNotFound, m.ID)
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.closed {
		return nil, ErrGatewayClosed
	}

	inst, ok := g.providers[m.ID.Provider()]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrProviderNotFound, m.ID.Provider())
	}

	if inst.authErr != nil {
		return nil, g.wrapInitAuthError(inst)
	}

	if inst.embeddingProv == nil || !m.Capabilities.SupportsEmbedding() {
		return nil, fmt.Errorf("%w: model %q does not support embeddings", ErrUnsupportedCapability, m.ID)
	}

	model, err := embedding.NewModel(inst.embeddingProv, m.ID.Name(), nil)
	if err != nil {
		return nil, fmt.Errorf("gateway: failed to create embedding model: %w", err)
	}
	p := m.Profile()

	return model.WithProfile(&p).WithMiddleware(errorEnrichingEmbeddingMiddleware(inst, g.authObserver)), nil
}

func (g *gatewayImpl) wrapInitAuthError(inst *providerInstance) error {
	if !errors.Is(inst.authErr, ErrInvalidConfig) &&
		(errors.Is(inst.authErr, ErrMissingCredential) || errors.Is(inst.authErr, loomauth.ErrAuthRequired)) {
		return wrapProviderAuthError(inst, g.authObserver, inst.authErr)
	}

	return inst.authErr
}

func (inst *providerInstance) catalogProfile(prof profile.Profile) profile.Profile {
	if inst.sanitizeProfile != nil {
		return inst.sanitizeProfile(prof)
	}

	return prof
}

func (inst *providerInstance) profileForModel(ctx context.Context, modelID string) (profile.Profile, bool) {
	for _, client := range inst.clients() {
		if pp, ok := client.(profile.Provider); ok {
			if prof, found := pp.GetProfile(modelID); found {
				return inst.catalogProfile(prof), true
			}
		}
	}

	if inst.profileDiscovery != nil {
		prof, found := inst.profileDiscovery.find(ctx, modelID)
		return inst.catalogProfile(prof), found
	}

	return profile.Profile{}, false
}

func (g *gatewayImpl) GetProfile(qualifiedID string) (profile.Profile, bool) {
	return g.GetProfileContext(context.Background(), qualifiedID)
}

func (g *gatewayImpl) GetProfileContext(ctx context.Context, qualifiedID string) (profile.Profile, bool) {
	id := models.ID(qualifiedID)
	if ctx.Err() != nil || !id.Valid() {
		return profile.Profile{}, false
	}
	g.mu.RLock()
	inst, closed := g.providers[id.Provider()], g.closed
	g.mu.RUnlock()

	if inst == nil || closed {
		return profile.Profile{}, false
	}

	return inst.profileForModel(ctx, id.Name())
}
