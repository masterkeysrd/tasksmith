package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	providerauth "github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/runtime"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

// isInvalidProviderManifest checks static manifest fields (provider type and
// auth scheme) that would prevent the gateway from initializing this provider.
func isInvalidProviderManifest(def *warp.ModelProvider) bool {
	if def == nil {
		return true
	}

	return providers.ValidateSpec(providers.Spec{
		Name:     def.Metadata.Name,
		Type:     def.Spec.Type,
		Auth:     runtime.GatewayAuth(def.Spec.Auth, def.GetDir()),
		Endpoint: def.Spec.Endpoint,
		Headers:  def.Spec.Headers,
		Config:   def.Spec.Config,
	}) != nil
}

// providerStatusFor resolves the browser-facing status of one configured
// provider: a disabled manifest is always "disabled", an invalid manifest or
// gateway-reported invalid configuration is "invalid_config", a local endpoint
// needs no credential, an OAuth provider reports "missing_auth" until a token
// is stored, and everything else reports whether its configured secret resolves.
func providerStatusFor(
	rec workspace.ProviderRecord,
	wsEnv map[string]string,
	gwInvalid bool,
	authMgr *providerauth.Manager,
) (status string, hasKey bool, account string) {
	if !rec.Enabled {
		return "disabled", false, ""
	}

	if gwInvalid || isInvalidProviderManifest(rec.Def) {
		return "invalid_config", false, ""
	}
	ref := providerauth.ProviderRef{Name: rec.Name, Type: rec.Def.Spec.Type}

	facts := authMgr.EvaluateStatus(ref, runtime.GatewayAuth(rec.Def.Spec.Auth, rec.Def.GetDir()), wsEnv)
	switch {
	case facts.Health != providerauth.HealthOK:
		return string(facts.Health), false, facts.Account
	case !facts.Available():
		return "missing_auth", false, ""
	case !facts.ManagedOAuth && (isLocalEndpoint(rec.Def) || rec.Name == "ollama"):
		return "local", true, ""
	default:
		return "active", true, facts.Account
	}
}

func isLocalEndpoint(def *warp.ModelProvider) bool {
	if def == nil {
		return false
	}
	endpoint := strings.ToLower(strings.TrimSpace(def.Spec.Endpoint))

	return strings.HasPrefix(endpoint, "http://localhost") ||
		strings.HasPrefix(endpoint, "http://127.0.0.1") ||
		strings.HasPrefix(endpoint, "http://[::1]")
}

func providerModelInfos(def *warp.ModelProvider) []api.ProviderModelInfo {
	if def == nil || len(def.Spec.Models) == 0 {
		return nil
	}

	out := make([]api.ProviderModelInfo, 0, len(def.Spec.Models))
	for _, m := range def.Spec.Models {
		out = append(out, api.ProviderModelInfo{
			ID:      m.ID,
			Name:    m.Name,
			Label:   m.Label,
			Aliases: slices.Clone(m.Aliases),
			Context: m.Limits.Context,
			Output:  m.Limits.Output,
		})
	}

	return out
}

func providerDefaultModel(def *warp.ModelProvider) string {
	if def == nil {
		return ""
	}

	return def.Spec.DefaultModels.ForRole(warp.ModelRoleCompletion)
}

// ListWorkspaceProviders returns every ModelProvider the workspace resolved
// across tiers — including disabled and shadowed ones the effective listing
// hides — with the manifest path, scope badge, and status the /providers
// browser renders.
func (d *Daemon) ListWorkspaceProviders(ctx context.Context, rawWS string) ([]api.WorkspaceProvider, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}
	ws := rt.Workspace()
	wsEnv := ws.Env()

	invalidByName := make(map[string]bool)

	if gw := rt.Gateway(); gw != nil {
		for _, info := range gw.ListProviders() {
			if info.InvalidConfig {
				invalidByName[info.Name] = true
			}
		}
	}

	records := ws.ProviderRecords()

	out := make([]api.WorkspaceProvider, 0, len(records))
	for _, rec := range records {
		status, hasKey, account := providerStatusFor(rec, wsEnv, invalidByName[rec.Name], d.auth)
		authEnv := workspace.ProviderAuthPrimaryEnv(rec.Def.Spec.Auth)

		authType := ""
		if rec.Def.Spec.Auth != nil {
			authType = rec.Def.Spec.Auth.Type
		}
		out = append(out, api.WorkspaceProvider{
			Name:         rec.Name,
			DisplayName:  cmp.Or(rec.Def.Metadata.DisplayName, rec.Name),
			Type:         rec.Def.Spec.Type,
			Endpoint:     rec.Def.Spec.Endpoint,
			Scope:        strings.ToLower(rec.Namespace),
			Path:         ws.PortablePath(rec.Path),
			Enabled:      rec.Enabled,
			Shadowed:     rec.Shadowed,
			Status:       status,
			HasKey:       hasKey,
			AuthType:     authType,
			AuthEnv:      authEnv,
			Account:      account,
			DefaultModel: providerDefaultModel(rec.Def),
			Models:       providerModelInfos(rec.Def),
			Writable:     rec.Writable,
			Overridable:  rec.Overridable,
		})
	}

	return out, nil
}

// providerAPIError maps the workspace patch layer's sentinel errors onto HTTP
// semantics so clients can distinguish "no such provider" from "read-only
// manifest" instead of parsing message text.
func providerAPIError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, workspace.ErrProviderNotFound):
		return errs.E(errs.NotFound, api.ErrCodeNotFound, err)
	case errors.Is(err, workspace.ErrProviderReadOnly):
		return errs.E(errs.Conflict, api.ErrCodeManifestReadOnly, err)
	default:
		return err
	}
}

// SetProviderEnabled patches spec.enabled on the named provider's manifest and
// hot-reloads the workspace so the gateway and model catalog agree immediately.
func (d *Daemon) SetProviderEnabled(
	ctx context.Context,
	rawWS, name string,
	enabled bool,
) ([]api.WorkspaceProvider, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(name) == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "provider name is required")
	}

	if err := providerAPIError(rt.Workspace().SetProviderEnabled(name, enabled)); err != nil {
		return nil, err
	}

	if err := rt.Reload(ctx); err != nil {
		return nil, fmt.Errorf("daemon: reload workspace after provider update: %w", err)
	}

	return d.ListWorkspaceProviders(ctx, rawWS)
}

// UpdateProviderModels replaces spec.models on the manifest owning the named
// provider, then hot-reloads the workspace.
func (d *Daemon) UpdateProviderModels(
	ctx context.Context,
	rawWS, name string,
	req api.UpdateProviderModelsRequest,
) ([]api.WorkspaceProvider, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(name) == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "provider name is required")
	}

	rec, ok := rt.Workspace().ProviderRecord(name)
	if !ok {
		return nil, providerAPIError(fmt.Errorf("%w: %s", workspace.ErrProviderNotFound, name))
	}

	if !rec.Writable {
		return nil, providerAPIError(
			fmt.Errorf("%w: provider %s manifest is not writable", workspace.ErrProviderReadOnly, name),
		)
	}
	preset := sync.OnceValue(func() *warp.ModelProvider {
		return workspace.FindProviderPreset(cmp.Or(rec.Def.Spec.Type, rec.Name))
	})

	edits := make([]workspace.ProviderModelEdit, 0, len(req.Models))
	for _, m := range req.Models {
		edit := workspace.ProviderModelEdit{
			ID:      m.ID,
			Name:    m.Name,
			Label:   m.Label,
			Aliases: m.Aliases,
			Context: m.Context,
			Output:  m.Output,
		}

		id := strings.TrimSpace(m.ID)
		if id != "" && !slices.ContainsFunc(rec.Def.Spec.Models, func(existing warp.ProviderModel) bool {
			return strings.TrimSpace(existing.ID) == id
		}) {
			edit.Catalog = catalogModelForAdd(rt.Gateway(), rec.Name, id, preset)
		}
		edits = append(edits, edit)
	}

	if err := providerAPIError(
		rt.Workspace().UpdateProviderModels(name, edits, req.DefaultModel, req.DefaultSet),
	); err != nil {
		return nil, err
	}

	if err := rt.Reload(ctx); err != nil {
		return nil, fmt.Errorf("daemon: reload workspace after provider update: %w", err)
	}

	return d.ListWorkspaceProviders(ctx, rawWS)
}

// catalogModelForAdd resolves metadata from the gateway or bundled preset.
func catalogModelForAdd(
	gw gateway.Gateway,
	provider, id string,
	preset func() *warp.ModelProvider,
) *warp.ProviderModel {
	if gw != nil {
		if prof, ok := gw.GetProfile(provider + "/" + id); ok {
			return manifestModelFromProfile(prof)
		}
	}

	if preset := preset(); preset != nil {
		for i := range preset.Spec.Models {
			if preset.Spec.Models[i].ID == id {
				return &preset.Spec.Models[i]
			}
		}
	}

	return nil
}

func manifestModelFromProfile(p profile.Profile) *warp.ProviderModel {
	var caps *warp.ProviderModelCapabilities

	if models.HasKnownCapabilities(p) {
		c := p.Capabilities

		caps = &warp.ProviderModelCapabilities{
			Completion:  new(c.Completion),
			Decision:    new(c.Decision),
			Embedding:   new(c.Embedding),
			Attachment:  new(c.Attachment),
			Tools:       new(c.ToolCall),
			Temperature: new(c.Temperature),
		}
		if len(p.Modalities.Inputs)+len(p.Modalities.Outputs) > 0 {
			caps.Modalities = &warp.ProviderModelModalities{}
			for _, modality := range p.Modalities.Inputs {
				caps.Modalities.Input = append(caps.Modalities.Input, string(modality))
			}

			for _, modality := range p.Modalities.Outputs {
				caps.Modalities.Output = append(caps.Modalities.Output, string(modality))
			}
		}

		for _, option := range c.ReasoningOptions {
			thinking := warp.ProviderModelThinkingCapability{Type: warp.ThinkingStrategy(option.Type)}
			switch option.Type {
			case "effort":
				thinking.AllowedEfforts = slices.Clone(option.Values)
				if option.Default != "" {
					thinking.Default = option.Default
				}
			case "budget", "budget_tokens":
				thinking.Type = warp.ThinkingStrategyBudget

				thinking.MaxBudgetTokens = option.Max
				if value, err := strconv.Atoi(option.Default); err == nil {
					thinking.Default = value
				}
			case "toggle":
				if value, err := strconv.ParseBool(option.Default); err == nil {
					thinking.Default = value
				}
			case "adaptive":
			default:
				continue
			}

			caps.Thinking = append(caps.Thinking, thinking)
		}
	}

	model := &warp.ProviderModel{
		ID:    p.ID,
		Name:  p.ID,
		Label: p.Name,
		Limits: warp.ProviderModelLimits{
			Context:    p.Limits.Context,
			Output:     p.Limits.Output,
			Dimensions: p.Limits.Dimensions,
		},
		Capabilities: caps,
	}
	if cost := p.Pricing; !cost.IsZero() {
		model.Cost = &warp.ProviderModelCost{
			Input:      cost.Input,
			Output:     cost.Output,
			CacheRead:  cost.CacheRead,
			CacheWrite: cost.CacheWrite,
		}
		for _, tier := range cost.TieredLimits {
			model.Cost.Tiers = append(model.Cost.Tiers, warp.ProviderModelCostTier{
				Label: tier.EffectiveLabel(),
				Tier: warp.ProviderModelCostTierCondition{
					Type: string(tier.Condition.Type),
					Size: tier.Condition.Size,
				},
				Input:      tier.Input,
				Output:     tier.Output,
				CacheRead:  tier.CacheRead,
				CacheWrite: tier.CacheWrite,
			})
		}
	}

	return model
}

// AssignModelAliases saves the exact alias set one model should own, stripping
// each alias from other models across writable manifests first (the atomic
// move), then hot-reloads the workspace and returns the refreshed alias report.
func (d *Daemon) AssignModelAliases(
	ctx context.Context,
	rawWS string,
	req api.AssignModelAliasesRequest,
) (*api.AssignModelAliasesResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(req.Provider) == "" || strings.TrimSpace(req.Model) == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "provider and model are required")
	}

	if err := providerAPIError(
		rt.Workspace().AssignModelAliases(req.Provider, req.Model, req.Aliases, req.DefaultHere),
	); err != nil {
		return nil, err
	}

	if err := rt.Reload(ctx); err != nil {
		return nil, fmt.Errorf("daemon: reload workspace after alias update: %w", err)
	}

	providers, err := d.ListWorkspaceProviders(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	return &api.AssignModelAliasesResponse{
		Providers: providers,
		Aliases:   aliasAssignmentsAPI(rt.Workspace()),
	}, nil
}

func aliasAssignmentsAPI(ws *workspace.Workspace) []api.AliasAssignment {
	records := ws.AliasAssignments()

	out := make([]api.AliasAssignment, 0, len(records))
	for _, rec := range records {
		item := api.AliasAssignment{Alias: rec.Alias, WorkspaceDefault: rec.Workspace}
		if len(rec.Owners) > 0 {
			item.Provider = rec.Owners[0].Provider
			item.Model = rec.Owners[0].Model
		}

		if len(rec.Duplicates) > 0 {
			item.Duplicate = true
			for _, dup := range rec.Duplicates {
				item.Duplicates = append(item.Duplicates, dup.Provider+"/"+dup.Model)
			}
		}
		out = append(out, item)
	}

	return out
}

// ListAliasAssignments returns the workspace-wide bare-alias report used by the
// shared model alias editor.
func (d *Daemon) ListAliasAssignments(ctx context.Context, rawWS string) ([]api.AliasAssignment, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	return aliasAssignmentsAPI(rt.Workspace()), nil
}

// CreateProvider authors a new ModelProvider manifest in the user or workspace
// scope. A supplied API key is written exclusively to the scope's .env file and
// referenced from the manifest through a ${env:...} expression, so no secret is
// ever stored in YAML.
func (d *Daemon) CreateProvider(
	ctx context.Context,
	rawWS string,
	req api.CreateProviderRequest,
) (*api.WorkspaceProvider, error) {
	d.providerInstallMu.Lock()
	defer d.providerInstallMu.Unlock()

	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	planned, err := rt.Workspace().PrepareProviderManifest(req)
	if err != nil {
		return nil, err
	}
	name := planned.Manifest.Metadata.Name
	spec := planned.Manifest.Spec
	authType := strings.ToLower(strings.TrimSpace(req.AuthType))

	requestedAuth := runtime.GatewayAuth(spec.Auth, "")
	if authType != "" {
		if requestedAuth == nil {
			requestedAuth = &providerauth.Config{}
		}
		requestedAuth.Type = providerauth.Type(authType)
	}

	if err := providers.ValidateSpec(providers.Spec{
		Name:     name,
		Type:     cmp.Or(strings.TrimSpace(req.Type), spec.Type),
		Endpoint: spec.Endpoint,
		Headers:  spec.Headers,
		Config:   spec.Config,
		Auth:     requestedAuth,
	}); err != nil {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, err)
	}

	if err := planned.Publish(); err != nil {
		return nil, err
	}

	if err := rt.Reload(ctx); err != nil {
		return nil, fmt.Errorf("daemon: reload workspace after provider create: %w", err)
	}

	if planned.Scope() == "user" {
		d.reloadAllWorkspaces(ctx)
	}

	providers, err := d.ListWorkspaceProviders(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	for _, p := range providers {
		if p.Name == name {
			p.SkippedPresetAliases = planned.SkippedPresetAliases
			return &p, nil
		}
	}

	return nil, errs.E(
		errs.Internal, api.ErrCodeError,
		fmt.Sprintf("provider %q was written but is not visible after reload", name),
	)
}

// ListProviderCatalog returns the models a provider type offers, so the
// /providers model manager can offer a curated list (context window, pricing,
// capabilities) instead of asking for raw IDs. It uses the gateway's catalog
// when available and falls back to the built-in preset.
func (d *Daemon) ListProviderCatalog(ctx context.Context, rawWS, name string) ([]api.ProviderCatalogEntry, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)

	rec, ok := rt.Workspace().ProviderRecord(name)
	if !ok {
		return nil, errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("provider %q not found", name))
	}

	var profiles []profile.Profile

	var available bool
	if gw := rt.Gateway(); gw != nil {
		profiles, available, err = gw.ListModels(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("discover models for %q: %w", name, err)
		}
	}

	declared := make(map[string]bool)
	for _, m := range rec.Def.Spec.Models {
		declared[m.ID] = true
	}

	providerType := cmp.Or(rec.Def.Spec.Type, name)

	var out []api.ProviderCatalogEntry

	if available {
		out = make([]api.ProviderCatalogEntry, 0, len(profiles))
		for _, p := range profiles {
			projected := models.Merge(models.Normalize(name, p.ID), providerType, nil, &p).ToAPI()
			out = append(out, api.ProviderCatalogEntry{
				ID:           p.ID,
				Name:         cmp.Or(p.Name, p.ID),
				Description:  projected.Description,
				ContextLimit: p.Limits.Context,
				OutputLimit:  p.Limits.Output,
				Capabilities: projected.Capabilities,
				Pricing:      projected.Pricing,
				Listed:       declared[p.ID],
			})
		}
	} else if preset := workspace.FindProviderPreset(providerType); preset != nil {
		out = make([]api.ProviderCatalogEntry, 0, len(preset.Spec.Models))
		for _, m := range preset.Spec.Models {
			projected := models.Merge(models.Normalize(name, m.ID), providerType, &m, nil).ToAPI()
			out = append(out, api.ProviderCatalogEntry{
				ID:           m.ID,
				Name:         cmp.Or(m.Label, m.Name, m.ID),
				Description:  projected.Description,
				ContextLimit: m.Limits.Context,
				OutputLimit:  m.Limits.Output,
				Capabilities: projected.Capabilities,
				Pricing:      projected.Pricing,
				Listed:       declared[m.ID],
			})
		}
	}

	slices.SortFunc(out, func(a, b api.ProviderCatalogEntry) int {
		return cmp.Compare(a.ID, b.ID)
	})

	return out, nil
}
