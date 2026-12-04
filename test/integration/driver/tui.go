package driver

import (
	"context"
	"testing"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

type TUI struct{ d *Driver }

func (d *Driver) TUI() TUI { return TUI{d} }

func (ui TUI) Start(t *testing.T, view kx.Node, width, height int) (*testutils.App, *controller.Controller) {
	t.Helper()
	st := controller.New()
	t.Cleanup(st.Close)
	st.SetClient(ui.d.Daemon().Client())

	return testutils.StartApp(t, controller.Provider(st, view), width, height), st
}

func (ui TUI) Run(ctx context.Context, opts cli.Options) (cli.RunResult, error) {
	opts.Client = ui.d.Daemon().Client()
	opts.Workspace = ui.d.Env().Workspace().Dir()

	return cli.Run(ctx, opts)
}
