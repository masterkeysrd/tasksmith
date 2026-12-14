package cli

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/command"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

// CtrlCTimeout is the duration before the Ctrl+C confirmation resets.
const CtrlCTimeout = 2 * time.Second

type AppProps struct {
	Controller *controller.Controller
	StatusLine *kites.Store[state.StatusLineState]
}

// App is the root REPL UI component, wrapped in a wind.Provider.
var App = kx.FC("App", func(props AppProps) kx.Node {
	queryClient := kx.UseMemo(wind.NewClient)
	kx.UseEffectCleanup(func() func() {
		return queryClient.Close
	}, queryClient)

	// TerminalStatus mounts beside the app rather than inside it because the
	// onboarding wizard swaps the whole content subtree, and terminal status
	// reporting must survive that swap.
	sl := kx.UseMemo(func() *kites.Store[state.StatusLineState] {
		if props.StatusLine != nil {
			return props.StatusLine
		}

		return state.NewStatusLine()
	}, props.StatusLine)

	return state.StatusLineCtx.Provider(sl,
		controller.Provider(props.Controller,
			wind.Provider(wind.ProviderProps{Client: queryClient}, AppContent()),
			components.TerminalStatus(),
		),
	)
})

var AppContent = kx.FC("AppContent", func(_ kx.NoProps) kx.Node {
	st := controller.Use()
	app := trail.UseApp()
	exitRequested := state.UseApp(func(s state.AppState) bool {
		return s.ExitRequested
	})

	kx.UseLayoutEffect(func() {
		if exitRequested && app != nil {
			app.Exit(nil)
		}
	}, exitRequested)

	onboardingReq := state.UseApp(func(s state.AppState) *state.OnboardingRequest {
		return s.Onboarding
	})

	if onboardingReq != nil {
		return term.Box(
			term.BoxProps{
				Key: "onboarding-" + strconv.FormatUint(onboardingReq.ID, 10),
				Style: style.S().
					FlexDirection(style.FlexColumn).
					Width(style.Pct(100)),
			},
			components.OnboardingWizard.Props(components.OnboardingWizardProps{
				Request: *onboardingReq,
				Client:  st.Client(),
				OnFinish: func(offerInit bool) {
					st.App.Update((*state.AppState).CloseOnboarding)
					st.Workspace.Update(
						kites.Bind((*state.WorkspaceState).SetHasAgentsMD, onboardingReq.Status.HasAgentsMD),
					)

					if offerInit {
						st.AppendNotice("Workspace ready. No AGENTS.md found — generate one with /init.")
					}

					if st.Session.Get().Session == nil && st.Client() != nil {
						st.InitSession(context.Background(), st.Client(), controller.InitSessionOptions{})
					}
				},
				OnExit: func() {
					if onboardingReq.IsSetupCmd {
						st.App.Update((*state.AppState).CloseOnboarding)
						return
					}

					if app != nil {
						app.Exit(nil)
					}
				},
			}),
		)
	}

	return ReplShell()
})

var ReplShell = kx.FC("ReplShell", func(_ kx.NoProps) kx.Node {
	st := controller.Use()
	app := trail.UseApp()
	ctrlCPending := state.UseApp(state.AppState.IsCtrlCPending)
	mode := state.UseSession(state.SessionState.SelectMode)

	commands := state.UseWorkspace(state.WorkspaceState.SelectCommands)
	skills := state.UseWorkspace(state.WorkspaceState.SelectSkills)

	registry := kx.UseMemo(func() *command.Registry {
		r := command.NewRegistry(st)

		r.RegisterWorkspace(commands, skills)

		return r
	}, st, commands, skills)

	engine := kx.UseMemo(func() *autocomplete.Engine {
		e := autocomplete.New()
		for _, s := range registry.Sources() {
			_ = e.Register(s)
		}

		return e
	}, registry)

	views := kx.UseMemo(func() map[string]uicomponents.AutocompleteView {
		return command.CompletionViews(mode)
	}, mode)

	trail.UseInput(func(_ string, k event.KeyEvent) {
		if isCtrlC(k) {
			if st.App.Get().CtrlCPending {
				app.Exit(nil)
			} else {
				st.App.Update(kites.Bind((*state.AppState).SetCtrlCPending, true))
			}
		} else if st.App.Get().CtrlCPending {
			st.App.Update(kites.Bind((*state.AppState).SetCtrlCPending, false))
		}
	})

	kx.UseTimeout(func() {
		if st.App.Get().CtrlCPending {
			st.App.Update(kites.Bind((*state.AppState).SetCtrlCPending, false))
		}
	}, CtrlCTimeout, st, ctrlCPending)

	return term.Box.Style(
		style.S().
			FlexDirection(style.FlexColumn).
			Width(style.Pct(100)),
		components.Transcript(),
		components.ActiveStream(),
		components.Queue(),
		components.SubagentAlert(),
		components.DaemonAlert(),
		components.TipBar.Props(components.TipBarProps{}),
		components.Composer.Props(components.ComposerProps{
			Autocomplete:    engine,
			CompletionViews: views,
			OnSubmit: func(text string, attachments []api.Attachment) {
				if strings.HasPrefix(text, command.MCPRefPrefix) {
					registry.SubmitMCPReference(text, attachments...)
					return
				}

				if strings.HasPrefix(text, "/") {
					if err := registry.Execute(text); err != nil {
						// A line no local handler owns may still be a workspace
						// command, skill, or MCP prompt the daemon resolves, so
						// forward it instead of failing locally.
						if errors.Is(err, command.ErrUnknownCommand) {
							st.Send(text, attachments...)
							return
						}
						st.AppendError("Error", err.Error())
					}

					return
				}

				if strings.HasPrefix(text, "!") {
					st.SendCommand(strings.TrimSpace(text[1:]))
					return
				}
				// An MCP reference runs or attaches the referenced item instead of
				// being forwarded to the model as a bare token.
				if registry.SubmitMCPReference(text, attachments...) {
					return
				}
				st.Send(text, attachments...)
			},
			OnCancel:       st.Cancel,
			OnCycleMode:    func() { _ = st.CycleMode() },
			OnRecallQueued: st.RecallQueuedItems,
		}),
		components.Slot(),
		components.Tasks(),
		components.StatusLine(),
	)
})

func isCtrlC(k event.KeyEvent) bool {
	return k.Code == key.CtrlC || k.MatchString("ctrl+c")
}
