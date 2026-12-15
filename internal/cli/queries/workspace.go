package queries

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
)

type rulesKey struct{ client *client.Client }

func UseRules() wind.Result[[]api.Rule] {
	c := controller.Use().Client()
	return useTimedClientQuery(c, rulesKey{c}, true, 15*time.Second, c.ListRules)
}

func InvalidateRules(cache *wind.Client, c *client.Client) {
	key := rulesKey{c}
	cache.CancelQueries(key)
	cache.InvalidateQueries(key)
}

type toolsKey struct {
	client *client.Client
	agent  string
}

func fetchWorkspaceTools(ctx context.Context, c *client.Client, agent string) ([]api.Tool, error) {
	list, err := c.ListTools(ctx, agent)
	if err == nil || agent == "" || ctx.Err() != nil {
		return list, err
	}

	fallback, fallbackErr := c.ListTools(ctx, "")
	if fallbackErr != nil {
		return nil, err
	}

	return fallback, nil
}

func UseTools(agent string) wind.Result[[]api.Tool] {
	c := controller.Use().Client()

	return useTimedClientQuery(
		c,
		toolsKey{c, agent},
		true,
		15*time.Second,
		func(ctx context.Context) ([]api.Tool, error) {
			return fetchWorkspaceTools(ctx, c, agent)
		},
	)
}

func InvalidateTools(cache *wind.Client, c *client.Client) {
	match := func(k toolsKey) bool { return k.client == c }
	wind.CancelQueriesOf(cache, match)
	wind.InvalidateQueriesOf(cache, match)
}

type modelsKey struct{}

func UseModels() wind.Result[[]api.Model] {
	c := controller.Use().Client()
	return useClientQuery(c, modelsKey{}, true, c.ListModels)
}

type agentsKey struct{}

func UseAgents() wind.Result[[]api.Agent] {
	c := controller.Use().Client()
	return useClientQuery(c, agentsKey{}, true, c.ListAgents)
}

func InvalidateModels(cache *wind.Client) { cache.InvalidateQueries(modelsKey{}) }

type permissionsKey struct{}

func UsePermissions() wind.Result[api.PermissionsResponse] {
	c := controller.Use().Client()

	return useClientQuery(c, permissionsKey{}, true, func(ctx context.Context) (api.PermissionsResponse, error) {
		resp, err := c.Permissions(ctx)
		if resp == nil || err != nil {
			return api.PermissionsResponse{}, err
		}

		return *resp, nil
	})
}

type sandboxKey struct{}

func UseSandbox() wind.Result[api.SandboxResponse] {
	c := controller.Use().Client()

	return useClientQuery(c, sandboxKey{}, true, func(ctx context.Context) (api.SandboxResponse, error) {
		resp, err := c.GetSandbox(ctx)
		if resp == nil || err != nil {
			return api.SandboxResponse{}, err
		}

		return *resp, nil
	})
}

type EditPermissionRule struct {
	Scope            api.PermissionScope
	Effect           api.PermissionEffect
	OldRule, NewRule string
}

func UseAddPermissionRule(done func(error)) wind.MutationResult[api.PermissionRuleRequest] {
	c := controller.Use().Client()

	return useMutation(c, func(ctx context.Context, p api.PermissionRuleRequest) (struct{}, error) {
		_, err := c.AddPermissionRule(ctx, p)
		return struct{}{}, err
	}, invalidateOnSuccess[api.PermissionRuleRequest](permissionsKey{}, done))
}

func UseRemovePermissionRule(done func(error)) wind.MutationResult[api.PermissionRuleRequest] {
	c := controller.Use().Client()

	return useMutation(c, func(ctx context.Context, p api.PermissionRuleRequest) (struct{}, error) {
		_, err := c.RemovePermissionRule(ctx, p)
		return struct{}{}, err
	}, invalidateOnSuccess[api.PermissionRuleRequest](permissionsKey{}, done))
}

func UseEditPermissionRule(done func(error)) wind.MutationResult[EditPermissionRule] {
	c := controller.Use().Client()

	return useMutation(c, func(ctx context.Context, p EditPermissionRule) (struct{}, error) {
		addReq := api.PermissionRuleRequest{
			Scope:  p.Scope,
			Effect: p.Effect,
			Rule:   p.NewRule,
		}
		if _, err := c.AddPermissionRule(ctx, addReq); err != nil {
			return struct{}{}, err
		}

		removeOldReq := api.PermissionRuleRequest{
			Scope:  p.Scope,
			Effect: p.Effect,
			Rule:   p.OldRule,
		}
		if _, err := c.RemovePermissionRule(ctx, removeOldReq); err != nil {
			return struct{}{}, err
		}

		return struct{}{}, nil
	}, invalidateOnSuccess[EditPermissionRule](permissionsKey{}, done))
}

func UseUpdateSandbox(done func(error)) wind.MutationResult[api.UpdateSandboxRequest] {
	c := controller.Use().Client()

	return useMutation(c, func(ctx context.Context, p api.UpdateSandboxRequest) (struct{}, error) {
		_, err := c.UpdateSandbox(ctx, p)
		return struct{}{}, err
	}, invalidateOnSuccess[api.UpdateSandboxRequest](sandboxKey{}, done))
}

type settingsKey struct{ client *client.Client }

func UseSettings() wind.Result[api.SettingsResponse] {
	c := controller.Use().Client()

	return useClientQuery(c, settingsKey{c}, true, func(ctx context.Context) (api.SettingsResponse, error) {
		resp, err := c.GetSettings(ctx)
		if resp == nil || err != nil {
			return api.SettingsResponse{}, err
		}

		return *resp, nil
	})
}

func UseUpdateSettings(done func(api.SettingsResponse, error)) wind.MutationResult[api.UpdateSettingsRequest] {
	c := controller.Use().Client()

	return useMutation(c, func(ctx context.Context, p api.UpdateSettingsRequest) (api.SettingsResponse, error) {
		resp, err := c.UpdateSettings(ctx, p)
		if resp == nil || err != nil {
			return api.SettingsResponse{}, err
		}

		return *resp, nil
	}, wind.MutationOptions[api.UpdateSettingsRequest, api.SettingsResponse]{
		OnSuccess: func(resp api.SettingsResponse, _ api.UpdateSettingsRequest, mc wind.MutationContext) {
			key := settingsKey{c}
			mc.Client.CancelQueries(key)
			wind.SetQueryData(mc.Client, key, resp)

			if done != nil {
				done(resp, nil)
			}
		},
		OnError: func(err error, _ api.UpdateSettingsRequest, _ wind.MutationContext) {
			if done != nil {
				done(api.SettingsResponse{}, err)
			}
		},
	})
}

func UseReloadWorkspace(success func(), failure func(error)) wind.MutationResult[struct{}] {
	st := controller.Use()
	reload := func(ctx context.Context, _ struct{}) (struct{}, error) {
		if st.Client() == nil {
			return struct{}{}, ErrClientUnavailable
		}

		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		return struct{}{}, st.ReloadWorkspace(requestCtx)
	}

	return wind.UseMutation(reload, wind.MutationOptions[struct{}, struct{}]{
		OnSuccess: func(_, _ struct{}, _ wind.MutationContext) { success() },
		OnError:   func(err error, _ struct{}, _ wind.MutationContext) { failure(err) },
	})
}

var ErrToolListingRefresh = errors.New("refreshing the tool listing failed")

type ToolToggle struct {
	Agent   string
	Name    string
	Enabled bool
}

func UseSetToolEnabled(
	onSuccess func(ToolToggle),
	onError func(ToolToggle, error),
) wind.MutationResult[ToolToggle] {
	c := controller.Use().Client()

	return useMutation(c, func(ctx context.Context, target ToolToggle) ([]api.Tool, error) {
		requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()

		if _, err := c.SetToolEnabled(requestCtx, target.Name, target.Enabled); err != nil {
			return nil, err
		}

		list, err := fetchWorkspaceTools(requestCtx, c, target.Agent)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrToolListingRefresh, err)
		}

		return list, nil
	}, wind.MutationOptions[ToolToggle, []api.Tool]{
		OnSuccess: func(list []api.Tool, target ToolToggle, mc wind.MutationContext) {
			key := toolsKey{c, target.Agent}
			mc.Client.CancelQueries(key)
			wind.SetQueryData(mc.Client, key, list)

			if onSuccess != nil {
				onSuccess(target)
			}
		},
		OnError: func(err error, target ToolToggle, _ wind.MutationContext) {
			if onError != nil {
				onError(target, err)
			}
		},
	})
}
