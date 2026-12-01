package driver

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type Workspaces struct{ cli *client.Client }

func (w Workspaces) Create(t testing.TB, ws *testutil.Workspace) (*testutil.Workspace, error) {
	_, err := w.Info(t, ws.Dir())
	return ws, err
}

func (w Workspaces) CreateTrusted(t testing.TB, ws *testutil.Workspace) (*testutil.Workspace, error) {
	if err := w.cli.WithCWD(ws.Dir()).TrustWorkspace(t.Context(), api.TrustScopeFolder); err != nil {
		return nil, err
	}

	return w.Create(t, ws)
}

func (w Workspaces) Info(t testing.TB, dir string) (*api.Workspace, error) {
	return w.cli.WithCWD(dir).GetWorkspace(t.Context())
}

func (w Workspaces) ListTools(t testing.TB, dir string) ([]api.Tool, error) {
	return w.cli.WithCWD(dir).ListTools(t.Context(), "")
}

func (w Workspaces) ListMCP(t testing.TB, dir string) ([]api.MCPServer, error) {
	return w.cli.WithCWD(dir).ListMCPs(t.Context())
}

func (w Workspaces) SetToolEnabled(t testing.TB, dir, name string, enabled bool) ([]api.Tool, error) {
	return w.cli.WithCWD(dir).SetToolEnabled(t.Context(), name, enabled)
}

func (w Workspaces) SetMCPEnabled(t testing.TB, dir, name string, enabled bool) ([]api.MCPServer, error) {
	return w.cli.WithCWD(dir).SetMCPEnabled(t.Context(), name, enabled)
}

func (w Workspaces) Settings(t testing.TB, dir string) (*api.WorkspaceStatus, error) {
	return w.cli.WithCWD(dir).GetWorkspaceStatus(t.Context())
}

func (w Workspaces) Providers(t testing.TB, dir string) ([]api.ProviderSummary, error) {
	return w.cli.WithCWD(dir).ListProviders(t.Context())
}

func (w Workspaces) Auth(t testing.TB, dir, name string) (*api.ProviderAuthResponse, error) {
	return w.cli.WithCWD(dir).GetProviderAuthStatus(t.Context(), name)
}
