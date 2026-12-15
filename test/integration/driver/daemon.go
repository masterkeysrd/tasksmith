package driver

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
)

type Daemon struct {
	cli        *client.Client
	raw        *daemon.Daemon
	httpClient *http.Client
}

func (d *Daemon) Client() *client.Client { return d.cli }

func (d *Daemon) Raw() *daemon.Daemon { return d.raw }

func (d *Daemon) SocketPath() string { return d.cli.SocketPath() }

func (d *Daemon) Health(t testing.TB) (*api.HealthResponse, error) { return d.cli.Health(t.Context()) }

func (d *Daemon) Shutdown(t testing.TB) error { return d.cli.Shutdown(t.Context()) }

func (d *Daemon) ReloadWorkspaces(t testing.TB, dir string) error {
	return d.cli.WithCWD(dir).ReloadWorkspace(t.Context())
}

func (d *Daemon) GetRaw(t testing.TB, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://unix"+path, nil)
	if err != nil {
		return nil, err
	}

	return d.httpClient.Do(req)
}

func ipcHTTPClient(path string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return sys.DialIPC(ctx, path)
			},
		},
	}
}
