package queries

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

// Serialize the cancellation check with publication so a superseded request cannot overwrite a newer result.
var mcpPublishMu sync.Mutex

func PublishMCPServers(st *controller.Controller, ctx context.Context, servers []api.MCPServer) error {
	mcpPublishMu.Lock()
	defer mcpPublishMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	st.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetMCPServers, servers))

	return nil
}

func RefreshMCPServers(st *controller.Controller, ctx context.Context) ([]api.MCPServer, error) {
	c := st.Client()
	if c == nil {
		return nil, nil
	}

	list, err := c.ListMCPs(ctx)
	if err != nil {
		return nil, err
	}

	return list, PublishMCPServers(st, ctx, list)
}

var ErrMCPListingRefresh = errors.New("MCP listing failed")

func UseReloadMCPWorkspace() func(struct{}, func(int, error)) {
	st := controller.Use()

	return useAction(2*time.Minute, func(ctx context.Context, _ struct{}) (int, error) {
		if st.Client() == nil {
			return 0, ErrClientUnavailable
		}

		if err := st.ReloadWorkspace(ctx); err != nil {
			return 0, err
		}

		list, err := RefreshMCPServers(st, ctx)
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrMCPListingRefresh, err)
		}

		return len(list), nil
	})
}

type builtinMCPsKey struct{ client *client.Client }

func UseBuiltinMCPs() wind.Result[[]api.BuiltinMCP] {
	c := controller.Use().Client()

	return useTimedClientQuery(c, builtinMCPsKey{c}, true, 15*time.Second, c.ListBuiltinMCPs)
}

func UseEnableBuiltinMCP() func(api.EnableBuiltinMCPRequest, func(string, error)) {
	st := controller.Use()
	cache := UseCache()

	return useAction(2*time.Minute, func(ctx context.Context, req api.EnableBuiltinMCPRequest) (string, error) {
		c := st.Client()
		if c == nil {
			return "", ErrClientUnavailable
		}

		servers, err := c.EnableBuiltinMCP(ctx, req)
		if err != nil {
			return "", err
		}

		if err := PublishMCPServers(st, ctx, servers); err != nil {
			return "", err
		}

		key := builtinMCPsKey{c}
		cache.CancelQueries(key)
		cache.InvalidateQueries(key)

		for _, server := range servers {
			if server.Name == req.Name {
				return "Enabled " + req.Name + " (" + req.Scope + ").", nil
			}
		}

		if req.Scope == "workspace" {
			return "Created .agents/mcps/" + req.Name + ".mcp.md — run /trust to approve and connect.", nil
		}

		return "Created " + req.Name + " (" + req.Scope + "), but it is not listed yet.", nil
	})
}

type MCPToggle struct {
	Name    string
	Enabled bool
}

func UseSetMCPEnabled() func(MCPToggle, func(string, error)) {
	st := controller.Use()

	return useAction(2*time.Minute, func(ctx context.Context, p MCPToggle) (string, error) {
		c := st.Client()
		if c == nil {
			return "", ErrClientUnavailable
		}

		list, err := c.SetMCPEnabled(ctx, p.Name, p.Enabled)
		if err != nil {
			return "", err
		}

		if err := PublishMCPServers(st, ctx, list); err != nil {
			return "", err
		}

		if p.Enabled {
			return "Enabled " + p.Name + ".", nil
		}

		return "Disabled " + p.Name + ".", nil
	})
}

type MCPTool struct {
	Server string
	Path   string
	Name   string
}

func UseAllowMCPTool() func(MCPTool, func(string, error)) {
	st := controller.Use()

	return useAction(2*time.Minute, func(ctx context.Context, p MCPTool) (string, error) {
		c := st.Client()
		if c == nil {
			return "", ErrClientUnavailable
		}

		_, err := c.AllowMCPPolicy(
			ctx,
			p.Server,
			api.MCPAllowPolicyRequest{Kind: api.MCPAllowPolicyKindTool, Value: p.Name},
		)
		if err != nil {
			return "", err
		}
		_, _ = RefreshMCPServers(st, ctx)

		return "Enabled " + p.Name + " in " + p.Path + ".", nil
	})
}

func UseRestartMCPServer(report func(string, api.MCPServer, error)) func(string) {
	st := controller.Use()
	mutation := wind.UseMutation(func(viewCtx context.Context, name string) (api.MCPServer, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(viewCtx), 2*time.Minute)
		defer cancel()

		c := st.Client()
		if c == nil {
			report(name, api.MCPServer{}, ErrClientUnavailable)
			return api.MCPServer{}, ErrClientUnavailable
		}

		server, err := c.RestartMCP(ctx, name)
		_, _ = RefreshMCPServers(st, ctx)
		report(name, server, err)

		return server, err
	})

	return mutation.Mutate
}
