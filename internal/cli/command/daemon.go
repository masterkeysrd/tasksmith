package command

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
)

func (r *Registry) registerDaemonCommands() {
	r.Register(Command{
		Name:        "daemon",
		Usage:       "/daemon [status|restart|start|stop]",
		Description: "Inspect or manage the background Brain Daemon",
		Handler:     r.handleDaemon,
		Complete:    completeDaemon,
	})
}

func (r *Registry) handleDaemon(args []string) error {
	sub := "status"
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}

	switch sub {
	case "", "status":
		r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
			Kind: state.SlotKindPicker,
			Data: DaemonBrowser,
		}))

		return nil

	case "restart":
		r.ctrl.AppendCommandOutput("/daemon restart", "Restarting daemon...")

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			h, err := r.ctrl.RestartDaemon(ctx)
			if err != nil {
				r.ctrl.AppendError("Error", err.Error())
				return
			}
			r.ctrl.AppendOutput(fmt.Sprintf("Daemon restarted (pid=%d).", h.PID))
		}()

		return nil

	case "start":
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			c := r.ctrl.Client()
			if c != nil {
				pingCtx, pingCancel := context.WithTimeout(ctx, 300*time.Millisecond)
				h, err := c.Health(pingCtx)
				pingCancel()

				if err == nil && h != nil {
					r.ctrl.AppendCommandOutput(
						"/daemon start",
						fmt.Sprintf("Daemon is already running (pid=%d).", h.PID),
					)

					return
				}
			}
			r.ctrl.AppendCommandOutput("/daemon start", "Starting daemon...")

			h, err := r.ctrl.StartDaemon(ctx)
			if err != nil {
				r.ctrl.AppendError("Error", err.Error())
				return
			}
			r.ctrl.AppendOutput(fmt.Sprintf("Daemon started (pid=%d).", h.PID))
		}()

		return nil

	case "stop":
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			if err := r.ctrl.StopDaemon(ctx); err != nil {
				r.ctrl.AppendError("Error", err.Error())
				return
			}
			r.ctrl.AppendCommandOutput("/daemon stop", "Daemon stopped.")
		}()

		return nil

	default:
		return fmt.Errorf("unknown daemon subcommand %q (available: status, restart, start, stop)", sub)
	}
}

func completeDaemon(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return []autocomplete.Candidate{
		{Value: "status", Label: "status", Description: "Inspect daemon health and connection status"},
		{Value: "restart", Label: "restart", Description: "Restart the background Brain Daemon"},
		{Value: "start", Label: "start", Description: "Ensure the Brain Daemon is running"},
		{Value: "stop", Label: "stop", Description: "Gracefully stop the Brain Daemon"},
	}, nil
}

// DaemonBrowser renders an interactive view of daemon health and controls in <Slot />.
func DaemonBrowser(slotID string) kitex.Node {
	return daemonBrowserFC.Props(slotID)
}

var daemonBrowserFC = kitex.FC("DaemonBrowser", func(slotID string) kitex.Node {
	st := controller.Use()
	status := state.UseDaemonStatus()
	c := st.Client()

	sockPath := st.SocketPath()
	if sockPath == "" && c != nil {
		sockPath = c.SocketPath()
	}

	healthQuery := queries.UseDaemonHealth(sockPath)
	refreshHealth := func() {
		if c != nil {
			healthQuery.Refetch()
		}
	}
	previousStatus := kitex.UseRef(status)
	kitex.UseEffect(func() {
		if previousStatus.Current != status {
			previousStatus.Current = status
			refreshHealth()
		}
	}, status)

	actionMutation := queries.UseDaemonAction(sockPath)
	doStart := func() { actionMutation.Mutate("start") }
	doRestart := func() { actionMutation.Mutate("restart") }
	doStop := func() { actionMutation.Mutate("stop") }
	h := healthQuery.Data
	running := status == state.DaemonConnected && h != nil && !healthQuery.IsError
	busy := status == state.DaemonRestarting || actionMutation.IsPending
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"s", "r"}, Hint: "s/r", Label: "Start", Disabled: running || busy, OnPress: doStart},
		{Keys: []string{"r"}, Label: "Restart", Disabled: !running || busy, OnPress: doRestart},
		{Keys: []string{"x"}, Label: "Stop", Disabled: !running || busy, OnPress: doStop},
		{Keys: []string{"g"}, Label: "Refresh", Disabled: busy, OnPress: refreshHealth},
		{
			Keys:    []string{"esc", "escape", "q"},
			Label:   "Close",
			OnPress: func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID)) },
		},
	}, true)
	sheet := styles.UseCommon()

	badge := uicomponents.BadgeProps{Icon: "○", Label: "Offline", Tone: uicomponents.ToneError}
	notice := "  The background daemon is not running. Press s or r to start it."

	if busy {
		badge = uicomponents.BadgeProps{Icon: "↻", Label: "Restarting...", Tone: uicomponents.ToneWarning}
		notice = "  Stopping existing daemon and spawning a new background process..."
	} else if running {
		badge = uicomponents.BadgeProps{Icon: "●", Label: "Running", Tone: uicomponents.ToneSuccess}
		notice = ""
	}
	items := []uicomponents.KVItem{{Label: "Status", ValueNode: uicomponents.Badge(badge)}}

	if running && !busy {
		uptime := fmt.Sprintf("%s (started %s)",
			format.Duration(time.Since(h.StartedAt)),
			h.StartedAt.Format("2006-01-02 15:04:05"),
		)
		items = append(items,
			uicomponents.KVItem{Label: "Version", Value: daemonDisplayVersion(h)},
			uicomponents.KVItem{Label: "PID", Value: fmt.Sprint(h.PID)},
			uicomponents.KVItem{Label: "Uptime", Value: uptime},
		)
	}

	items = append(items, uicomponents.KVItem{Label: "Socket", Value: sockPath})
	if running && !busy {
		items = append(items, uicomponents.KVItem{
			Label: "Workspaces",
			ValueNode: kitex.Box.Style(sheet.Column,
				kitex.Span.Style(sheet.Primary,
					kitex.Textf("%d active", len(h.Workspaces)),
				),
				kitex.Map(h.Workspaces, func(ws string, _ int) kitex.Node {
					return kitex.Box.Style(sheet.Row,
						kitex.Span.Style(sheet.Secondary, kitex.Text("• "+ws)),
					)
				}),
			),
		})
	}

	return uicomponents.Panel(uicomponents.PanelProps{
		Title: "Brain Daemon", Notice: notice, Bindings: bindings,
	}, uicomponents.KVList(uicomponents.KVListProps{Items: items, Indent: 2}))
})

// daemonDisplayVersion renders the daemon build version from a health
// response, tolerating daemons that predate version reporting.
func daemonDisplayVersion(h *api.HealthResponse) string {
	if h == nil || strings.TrimSpace(h.Version) == "" {
		return "unknown"
	}

	return h.Version
}
