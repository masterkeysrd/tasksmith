package queries

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func RefreshProviderWorkspaceContext(st *controller.Controller, ctx context.Context) {
	c := st.Client()
	if c == nil {
		return
	}

	if ws, err := c.GetWorkspace(ctx); err == nil {
		st.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetWarnings, uistate.WorkspaceWarnings{
			Warnings: ws.Warnings,
			Sandbox:  ws.SandboxWarnings,
		}))
		st.Workspace.Update(
			kites.Bind((*uistate.WorkspaceState).SetDefaultAgent, strings.TrimSpace(ws.DefaultAgent)),
		)
	}

	if state := st.Session.Get(); state.Session != nil {
		if updated, err := c.GetSession(ctx, state.Session.ID); err == nil && updated != nil {
			st.SetSession(updated)
		}
		st.RefreshActiveModelQuota()

		return
	}
	st.RefreshDraftModelPreview(ctx)
	st.RefreshActiveModelQuota()
}

type ProviderToggle struct {
	Name    string
	Enabled bool
}
type ProviderModels struct {
	Name    string
	Request api.UpdateProviderModelsRequest
}

func useProviderUpdate[P any](
	run func(*client.Client, context.Context, P) ([]api.WorkspaceProvider, error),
) func(P, func(error)) {
	st := controller.Use()
	c := st.Client()
	cache := UseCache()
	mutate := useAction(2*time.Minute, func(ctx context.Context, p P) (struct{}, error) {
		if c == nil {
			return struct{}{}, ErrClientUnavailable
		}

		list, err := run(c, ctx, p)
		if err == nil {
			SetProvidersData(cache, c, list)
			RefreshProviderWorkspaceContext(st, ctx)
		}

		return struct{}{}, err
	})

	return func(p P, done func(error)) { mutate(p, func(_ struct{}, err error) { done(err) }) }
}

func UseSetProviderEnabled() func(ProviderToggle, func(error)) {
	return useProviderUpdate(
		func(c *client.Client, ctx context.Context, p ProviderToggle) ([]api.WorkspaceProvider, error) {
			return c.SetProviderEnabled(ctx, p.Name, p.Enabled)
		},
	)
}

func UseUpdateProviderModels() func(ProviderModels, func(error)) {
	return useProviderUpdate(
		func(c *client.Client, ctx context.Context, p ProviderModels) ([]api.WorkspaceProvider, error) {
			return c.UpdateProviderModels(ctx, p.Name, p.Request)
		},
	)
}

type ProviderCreate struct {
	Request     api.CreateProviderRequest
	BrowserOnly bool
}
type CreatedProvider struct {
	Provider api.WorkspaceProvider
	Verdict  string
}

func UseCreateProvider(c *client.Client) func(context.Context, ProviderCreate) (CreatedProvider, error) {
	st := controller.Use()
	cache := UseCache()

	return func(ctx context.Context, p ProviderCreate) (CreatedProvider, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()

		if c == nil {
			return CreatedProvider{}, ErrClientUnavailable
		}

		created, err := c.CreateProvider(ctx, p.Request)
		if err != nil {
			return CreatedProvider{}, err
		}
		verdict := ""

		if p.BrowserOnly {
			if !created.HasKey {
				verdict = " · sign in with /login " + created.Name
			}
		} else if list, err := c.ListProviderCatalog(ctx, created.Name); err != nil {
			verdict = " · connectivity check failed: " + err.Error()
		} else if len(list) == 0 {
			verdict = " · no catalog models visible (OpenAI-compatible endpoints list models via Manage models)"
		} else {
			verdict = fmt.Sprintf(" · %d catalog models visible", len(list))
		}
		InvalidateProviders(cache, c)
		RefreshProviderWorkspaceContext(st, ctx)

		return CreatedProvider{Provider: created, Verdict: verdict}, nil
	}
}

func UseRefetchProviders() func() {
	st := controller.Use()
	c := st.Client()
	cache := UseCache()
	refresh := useAction(15*time.Second, func(ctx context.Context, _ struct{}) (struct{}, error) {
		RefreshProviderWorkspaceContext(st, ctx)

		return struct{}{}, nil
	})

	return func() {
		if c != nil {
			InvalidateProviders(cache, c)
			refresh(struct{}{}, func(struct{}, error) {})
		}
	}
}

type workspaceProvidersKey struct{ client *client.Client }

func UseProviders() wind.Result[[]api.WorkspaceProvider] {
	c := controller.Use().Client()

	return useTimedClientQuery(
		c,
		workspaceProvidersKey{c},
		true,
		15*time.Second,
		func(ctx context.Context) ([]api.WorkspaceProvider, error) {
			return c.ListWorkspaceProviders(ctx)
		},
	)
}

type providerPresetsKey struct{ client *client.Client }

func UseProviderPresets(c *client.Client) wind.Result[[]api.ProviderSummary] {
	return useTimedClientQuery(
		c,
		providerPresetsKey{c},
		true,
		10*time.Second,
		func(ctx context.Context) ([]api.ProviderSummary, error) {
			return c.ListProviders(ctx)
		},
	)
}

type providerCatalogKey struct {
	client   *client.Client
	provider string
}

func UseProviderCatalog(c *client.Client, provider string) wind.Result[[]api.ProviderCatalogEntry] {
	return useTimedClientQuery(
		c,
		providerCatalogKey{c, provider},
		provider != "",
		10*time.Second,
		func(ctx context.Context) ([]api.ProviderCatalogEntry, error) {
			return c.ListProviderCatalog(ctx, provider)
		},
	)
}

type aliasAssignmentsKey struct{ client *client.Client }

func UseAliasAssignments() wind.Result[[]api.AliasAssignment] {
	c := controller.Use().Client()

	return useTimedClientQuery(c, aliasAssignmentsKey{c}, true, 15*time.Second, c.ListAliasAssignments)
}

type modelAliasesKey struct{ client *client.Client }

func UseModelAliases() wind.Result[api.AssignModelAliasesResponse] {
	c := controller.Use().Client()

	return useTimedClientQuery(
		c,
		modelAliasesKey{c},
		true,
		15*time.Second,
		func(ctx context.Context) (api.AssignModelAliasesResponse, error) {
			providers, assignments, err := loadAliasEditorContext(ctx, c)

			return api.AssignModelAliasesResponse{Providers: providers, Aliases: assignments}, err
		},
	)
}

// loadAliasEditorContext fetches the provider listing and the workspace alias
// report in one place so every caller of the editor loads the same context.
func loadAliasEditorContext(
	ctx context.Context,
	c *client.Client,
) ([]api.WorkspaceProvider, []api.AliasAssignment, error) {
	list, err := c.ListWorkspaceProviders(ctx)
	if err != nil {
		return nil, nil, err
	}

	aliases, err := c.ListAliasAssignments(ctx)
	if err != nil {
		return nil, nil, err
	}

	return list, aliases, nil
}

func UseAssignModelAliases(
	done func(api.AssignModelAliasesRequest, error),
) wind.MutationResult[api.AssignModelAliasesRequest] {
	c := controller.Use().Client()
	key := modelAliasesKey{c}

	return useMutation(
		c,
		func(ctx context.Context, req api.AssignModelAliasesRequest) (api.AssignModelAliasesResponse, error) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()

			return c.AssignModelAliases(ctx, req)
		},
		wind.MutationOptions[api.AssignModelAliasesRequest, api.AssignModelAliasesResponse]{
			OnSuccess: func(
				resp api.AssignModelAliasesResponse,
				req api.AssignModelAliasesRequest,
				mc wind.MutationContext,
			) {
				mc.Client.CancelQueries(key)
				wind.SetQueryData(mc.Client, key, resp)
				assignments := aliasAssignmentsKey{c}
				mc.Client.CancelQueries(assignments)
				wind.SetQueryData(mc.Client, assignments, resp.Aliases)
				InvalidateModels(mc.Client)
				done(req, nil)
			},
			OnError: func(err error, req api.AssignModelAliasesRequest, _ wind.MutationContext) { done(req, err) },
		},
	)
}

func SetProvidersData(cache *wind.Client, c *client.Client, list []api.WorkspaceProvider) {
	key := workspaceProvidersKey{c}
	cache.CancelQueries(key)
	wind.SetQueryData(cache, key, list)
	InvalidateModels(cache)
}

func InvalidateProviders(cache *wind.Client, c *client.Client) {
	key := workspaceProvidersKey{c}
	cache.CancelQueries(key)
	cache.InvalidateQueries(key)
	InvalidateModels(cache)
}
