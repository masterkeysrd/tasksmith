package queries

import (
	"context"
	"time"

	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
)

type workspaceProvidersKey struct{ client *client.Client }

func UseProviders() wind.Result[[]api.WorkspaceProvider] {
	c := store.Use().Client()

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
	c := store.Use().Client()

	return useTimedClientQuery(c, aliasAssignmentsKey{c}, true, 15*time.Second, c.ListAliasAssignments)
}

type modelAliasesKey struct{ client *client.Client }

func UseModelAliases() wind.Result[api.AssignModelAliasesResponse] {
	c := store.Use().Client()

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
	c := store.Use().Client()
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
