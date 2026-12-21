package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/kite/platform/clipboard"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/uv"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/tui/command"
	"github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// ErrInvalidOptions is returned when required [Options] fields are missing.
var ErrInvalidOptions = errors.New("repl: invalid options")

// Options holds configuration for starting the REPL.
type Options struct {
	Client      *client.Client
	Workspace   string
	Version     string
	SessionID   string
	Agent       string
	Model       string
	Title       string
	Backend     backend.Backend
	StartDaemon func(ctx context.Context, socketPath string) error

	// Sandbox is the requested sandbox isolation backend ("native" or
	// "local") for sessions this REPL creates. Empty means the daemon
	// resolves the host default (native when available).
	Sandbox api.SandboxMode

	// StartupNotices are appended to the transcript as warning notices once
	// the REPL boots (e.g. a daemon version skew the user should act on).
	StartupNotices []string

	// UpdateNotice is an optional cached update hint rendered in the startup
	// header banner.
	UpdateNotice string

	// Fullscreen runs the REPL in alt-screen mode with a scrollable transcript
	// viewport instead of inline scrollback flushing.
	Fullscreen bool

	// CheckUpdate optionally refreshes release availability asynchronously
	// after startup, returning a formatted summary when a newer release exists.
	CheckUpdate func(ctx context.Context) string
}

// Validate checks that all required fields in [Options] are provided.
func (o Options) Validate() error {
	if o.Client == nil {
		return fmt.Errorf("%w: client is required", ErrInvalidOptions)
	}

	if strings.TrimSpace(o.Workspace) == "" {
		return fmt.Errorf("%w: workspace is required", ErrInvalidOptions)
	}

	return nil
}

type RunResult struct {
	Session    *api.Session
	Usage      api.SessionUsage
	Quota      *api.ModelQuota
	QuotaError *api.QuotaError
}

// Run starts the REPL application using the Kite trail inline engine.
func Run(ctx context.Context, opts Options) (RunResult, error) {
	st := controller.New()
	defer st.Close()

	return runWithStore(ctx, opts, st)
}

func runWithStore(ctx context.Context, opts Options, st *controller.Controller) (RunResult, error) {
	if err := opts.Validate(); err != nil {
		return RunResult{}, err
	}

	theme.SetClient(theme.ClientCLI)
	sl := uistate.NewStatusLine()
	uistate.LoadStatusLine(sl)
	uistate.LoadCLISettings(st.App)
	components.ApplyIconMode(st.App, st.App.Get().IconMode)

	if opts.Client.CWD() == "" && opts.Workspace != "" {
		opts.Client = opts.Client.WithCWD(opts.Workspace)
	}

	uistate.SetHeaderMeta(st.App, opts.Version, opts.Workspace)

	if notice := strings.TrimSpace(opts.UpdateNotice); notice != "" {
		st.App.Update(kites.Bind((*uistate.AppState).SetUpdateNotice, notice))
	}

	if opts.CheckUpdate != nil {
		updateCtx, cancelUpdate := context.WithCancel(ctx)
		defer cancelUpdate()

		checkFn := opts.CheckUpdate

		go func() {
			if notice := strings.TrimSpace(checkFn(updateCtx)); notice != "" && updateCtx.Err() == nil {
				st.App.Update(kites.Bind((*uistate.AppState).SetUpdateNotice, notice))
			}
		}()
	}

	st.SetClient(opts.Client)
	st.SetProviderAuthLauncher(func(provider string) {
		command.EnqueueProviderAuthFor(st, provider)
	})

	for _, notice := range opts.StartupNotices {
		st.AppendWarning(notice)
	}

	status, err := opts.Client.GetWorkspaceStatus(ctx)
	if err == nil && status != nil && status.NeedsOnboarding && opts.SessionID == "" {
		st.StartOnboarding(opts.Workspace, *status, false)
	} else {
		st.InitSession(ctx, opts.Client, controller.InitSessionOptions{
			WorkspaceStatus: status,
			SessionID:       opts.SessionID,
			Agent:           opts.Agent,
			Model:           opts.Model,
			Title:           opts.Title,
			Sandbox:         opts.Sandbox,
			StartDaemon:     opts.StartDaemon,
		})
	}

	if opts.Fullscreen {
		if err := runFullscreen(ctx, opts, st, sl); err != nil {
			return RunResult{}, err
		}
	} else {
		trailOpts := []trail.Option{
			trail.WithCtrlCExit(false),
			trail.WithAppOptions(term.Options{Clipboard: clipboard.New()}),
		}
		if opts.Backend != nil {
			trailOpts = append(trailOpts, trail.WithBackend(opts.Backend))
		}

		root := App.Props(AppProps{Controller: st, StatusLine: sl})
		if err := trail.Run(ctx, root, trailOpts...); err != nil && !errors.Is(err, context.Canceled) {
			return RunResult{}, err
		}
	}

	return RunResult{
		Session:    st.Session.Get().Session,
		Usage:      st.Session.Get().Usage,
		Quota:      st.Session.Get().Quota,
		QuotaError: st.Session.Get().QuotaError,
	}, nil
}

func runFullscreen(
	ctx context.Context,
	opts Options,
	st *controller.Controller,
	sl *kites.Store[uistate.StatusLineState],
) error {
	b := opts.Backend
	if b == nil {
		var err error

		b, err = uv.New()
		if err != nil {
			return err
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	eng := term.New(
		b,
		term.WithOptions(term.Options{
			Clipboard: clipboard.New(),
		}),
		term.WithMouseMode(term.MouseModeTrack),
	)

	root := ui.CreateRoot(eng.Document().Body())
	defer root.Unmount()

	root.Render(App.Props(AppProps{
		Controller: st,
		StatusLine: sl,
		Fullscreen: true,
		OnExit:     cancel,
	}))

	if err := eng.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}

	return nil
}
