package cli

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/clipboard"
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/kite/style"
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

func isCtrlC(k event.KeyEvent) bool {
	return k.Code == key.CtrlC || k.MatchString("ctrl+c")
}

var appContent = kitex.FC("AppContent", func(_ kitex.NoProps) kitex.Node {
	st := controller.Use()
	app := trail.UseApp()
	doc := kitex.UseDocument()
	exitRequested := state.UseApp(func(s state.AppState) bool { return s.ExitRequested })

	kitex.UseEffect(func() {
		if d := doc(); d != nil {
			d.SetClipboardProvider(clipboard.New())
		}
	})

	kitex.UseLayoutEffect(func() {
		if exitRequested && app != nil {
			app.Exit(nil)
		}
	}, exitRequested)

	onboardingReq := state.UseApp(func(s state.AppState) *state.OnboardingRequest { return s.Onboarding })
	if onboardingReq != nil {
		return kitex.Box(
			kitex.BoxProps{
				Key: "onboarding-" + strconv.FormatUint(onboardingReq.ID, 10),
				Style: style.S().
					FlexDirection(style.FlexColumn).
					Width(style.Percent(100)),
			},
			components.OnboardingWizard(components.OnboardingWizardProps{
				Request: *onboardingReq,
				Client:  st.Client(),
				OnFinish: func(offerInit bool) {
					st.App.Update((*state.AppState).CloseOnboarding)

					if offerInit {
						st.AppendNotice("Workspace ready. No AGENTS.md found — generate one with /init.")
					}

					if st.Session.Get().Session == nil && st.Client() != nil {
						st.InitSession(context.Background(), st.Client(), controller.InitSessionOptions{})
					}
				},
				OnExit: func() {
					if app != nil {
						app.Exit(nil)
					}
				},
			}),
		)
	}

	return replShell()
})

var replShell = kitex.FC("ReplShell", func(_ kitex.NoProps) kitex.Node {
	st := controller.Use()
	app := trail.UseApp()
	ctrlCPending := state.UseApp(state.AppState.IsCtrlCPending)
	mode := state.UseSession(state.SessionState.SelectMode)

	commands := state.UseWorkspace(state.WorkspaceState.SelectCommands)
	skills := state.UseWorkspace(state.WorkspaceState.SelectSkills)

	registry := kitex.UseMemo(func() *command.Registry {
		r := command.NewRegistry(st)

		r.RegisterWorkspace(commands, skills)

		return r
	}, st, commands, skills)

	engine := kitex.UseMemo(func() *autocomplete.Engine {
		e := autocomplete.New()
		for _, s := range registry.Sources() {
			_ = e.Register(s)
		}

		return e
	}, registry)

	views := kitex.UseMemo(func() map[string]uicomponents.AutocompleteView {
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

	kitex.UseTimeout(func() {
		if st.App.Get().CtrlCPending {
			st.App.Update(kites.Bind((*state.AppState).SetCtrlCPending, false))
		}
	}, CtrlCTimeout, st, ctrlCPending)

	return kitex.Box.Style(
		style.S().
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)),
		components.Transcript(),
		components.ActiveStream(),
		components.Queue(),
		components.SubagentAlert(),
		components.DaemonAlert(),
		components.Composer(components.ComposerProps{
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
			OnCancel:    st.Cancel,
			OnCycleMode: func() { _ = st.CycleMode() },
		}),
		components.Slot(),
		components.Tasks(),
		components.DefaultStatusLine(),
	)
})

type AppProps struct {
	Controller *controller.Controller
	StatusLine *kites.Store[state.StatusLineState]
}

// App is the root REPL UI component, wrapped in a wind.Provider.
func App(props AppProps) kitex.Node {
	return appFC.Props(props)
}

var appFC = kitex.FC("App", func(props AppProps) kitex.Node {
	queryClient := kitex.UseMemo(func() *wind.Client {
		return wind.NewClient()
	})
	kitex.UseEffectCleanup(func() func() { return queryClient.Close }, queryClient)

	// TerminalStatus mounts beside the app rather than inside it because the
	// onboarding wizard swaps the whole content subtree, and terminal status
	// reporting must survive that swap.
	sl := kitex.UseMemo(func() *kites.Store[state.StatusLineState] {
		if props.StatusLine != nil {
			return props.StatusLine
		}

		return state.NewStatusLine()
	}, props.StatusLine)

	return state.StatusLineCtx.Provider(sl, controller.Provider(props.Controller,
		wind.Provider(wind.ProviderProps{Client: queryClient}, appContent()),
		components.TerminalStatus(),
	))
})
