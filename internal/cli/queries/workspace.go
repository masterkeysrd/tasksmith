package queries

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/promise"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
)

type modelsKey struct{}

func UseModels() wind.Result[[]api.Model] {
	c := store.Use().Client()
	return useClientQuery(c, modelsKey{}, true, c.ListModels)
}

type agentsKey struct{}

func UseAgents() wind.Result[[]api.Agent] {
	c := store.Use().Client()
	return useClientQuery(c, agentsKey{}, true, c.ListAgents)
}

func InvalidateModels(cache *wind.Client) { cache.InvalidateQueries(modelsKey{}) }

type permissionsKey struct{}

func UsePermissions() wind.Result[api.PermissionsResponse] {
	c := store.Use().Client()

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
	c := store.Use().Client()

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
	c := store.Use().Client()

	return useMutation(c, func(ctx context.Context, p api.PermissionRuleRequest) (struct{}, error) {
		_, err := c.AddPermissionRule(ctx, p)
		return struct{}{}, err
	}, invalidateOnSuccess[api.PermissionRuleRequest](permissionsKey{}, done))
}

func UseRemovePermissionRule(done func(error)) wind.MutationResult[api.PermissionRuleRequest] {
	c := store.Use().Client()

	return useMutation(c, func(ctx context.Context, p api.PermissionRuleRequest) (struct{}, error) {
		_, err := c.RemovePermissionRule(ctx, p)
		return struct{}{}, err
	}, invalidateOnSuccess[api.PermissionRuleRequest](permissionsKey{}, done))
}

func UseEditPermissionRule(done func(error)) wind.MutationResult[EditPermissionRule] {
	c := store.Use().Client()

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
	c := store.Use().Client()

	return useMutation(c, func(ctx context.Context, p api.UpdateSandboxRequest) (struct{}, error) {
		_, err := c.UpdateSandbox(ctx, p)
		return struct{}{}, err
	}, invalidateOnSuccess[api.UpdateSandboxRequest](sandboxKey{}, done))
}

func UseReloadWorkspace(success func(), failure func(error)) wind.MutationResult[struct{}] {
	st := store.Use()
	reload := promise.WrapWithProps(func(ctx context.Context, _ struct{}) (struct{}, error) {
		if st.Client() == nil {
			return struct{}{}, ErrClientUnavailable
		}

		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		return struct{}{}, st.ReloadWorkspace(requestCtx)
	})

	return wind.UseMutation(reload, wind.MutationOptions[struct{}, struct{}]{
		OnSuccess: func(_, _ struct{}, _ wind.MutationContext) { success() },
		OnError:   func(err error, _ struct{}, _ wind.MutationContext) { failure(err) },
	})
}

var ErrToolListingRefresh = errors.New("refreshing the tool listing failed")

type ToolToggle struct {
	Name    string
	Enabled bool
}

func UseSetToolEnabled(
	onSuccess func(ToolToggle),
	onError func(ToolToggle, error),
) wind.MutationResult[ToolToggle] {
	st := store.Use()
	c := st.Client()

	return useMutation(c, func(ctx context.Context, target ToolToggle) (struct{}, error) {
		requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()

		if _, err := c.SetToolEnabled(requestCtx, target.Name, target.Enabled); err != nil {
			return struct{}{}, err
		}

		if _, err := st.ForceRefreshWorkspaceTools(requestCtx); err != nil {
			return struct{}{}, fmt.Errorf("%w: %w", ErrToolListingRefresh, err)
		}

		return struct{}{}, nil
	}, wind.MutationOptions[ToolToggle, struct{}]{
		OnSuccess: func(_ struct{}, target ToolToggle, _ wind.MutationContext) {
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
