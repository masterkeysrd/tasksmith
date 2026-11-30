package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/clipboard"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/command"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

// CtrlCTimeout is the duration before the Ctrl+C confirmation resets.
const CtrlCTimeout = 2 * time.Second

func isCtrlC(k event.KeyEvent) bool {
	return k.Code == key.CtrlC || k.MatchString("ctrl+c")
}

var appContent = trail.SimpleFC("AppContent", func() trail.Node {
	st := store.Use()
	app := trail.UseApp()
	doc := kitex.UseDocument()
	ctrlCPending := store.UseApp(func(s store.AppState) bool { return s.CtrlCPending })
	exitRequested := store.UseApp(func(s store.AppState) bool { return s.ExitRequested })

	kitex.UseEffect(func() {
		if d := doc(); d != nil {
			d.SetClipboardProvider(clipboard.New())
		}
	}, []any{})

	kitex.UseLayoutEffect(func() {
		if exitRequested && app != nil {
			app.Exit(nil)
		}
	}, []any{exitRequested})

	onboardingActive := store.UseOnboarding(func(s store.OnboardingState) bool { return s.Active })
	if onboardingActive {
		return trail.Box(trail.BoxProps{
			Style: style.S().
				FlexDirection(style.FlexColumn).
				Width(style.Percent(100)),
		},
			components.OnboardingWizard(components.OnboardingWizardProps{
				Client: st.Client(),
				OnFinish: func() {
					st.CloseOnboarding()

					if st.GetOnboarding().OfferInit {
						st.AppendNotice("Workspace ready. No AGENTS.md found — generate one with /init.")
					}

					if st.GetSession().Session == nil && st.Client() != nil {
						st.InitSession(context.Background(), st.Client(), store.InitSessionOptions{})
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

	mode := store.UseSession(func(s store.SessionState) api.PermissionMode {
		return s.Config.Mode
	})

	commands := store.UseApp(func(s store.AppState) *[]api.Command { return s.Commands })
	skills := store.UseApp(func(s store.AppState) *[]api.Skill { return s.Skills })

	registry := kitex.UseMemo(func() *command.Registry {
		r := command.NewRegistry(st)

		var cmds []api.Command
		if commands != nil {
			cmds = *commands
		}

		var sks []api.Skill
		if skills != nil {
			sks = *skills
		}
		r.RegisterWorkspace(cmds, sks)

		return r
	}, []any{st, commands, skills})

	engine := kitex.UseMemo(func() *autocomplete.Engine {
		e := autocomplete.New()
		for _, s := range registry.Sources() {
			_ = e.Register(s)
		}

		return e
	}, []any{registry})

	views := kitex.UseMemo(func() map[string]uicomponents.AutocompleteView {
		return command.CompletionViews(mode)
	}, []any{mode})

	trail.UseInput(func(_ string, k event.KeyEvent) {
		if isCtrlC(k) {
			if st.GetApp().CtrlCPending {
				app.Exit(nil)
			} else {
				st.SetCtrlCPending(true)
			}
		} else if st.GetApp().CtrlCPending {
			st.SetCtrlCPending(false)
		}
	})

	trail.UseTimeout(func() {
		if st.GetApp().CtrlCPending {
			st.SetCtrlCPending(false)
		}
	}, CtrlCTimeout, []any{st, ctrlCPending})

	return trail.Box(trail.BoxProps{
		Style: style.S().
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)),
	},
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
	Store *store.Store
}

// App is the root REPL UI component, wrapped in a wind.Provider.
var App = trail.FC("App", func(props AppProps) trail.Node {
	queryClient := kitex.UseMemo(func() *wind.Client {
		return wind.NewClient()
	}, []any{})

	// TerminalStatus mounts beside the app rather than inside it because the
	// onboarding wizard swaps the whole content subtree, and terminal status
	// reporting must survive that swap.
	return store.Provider(props.Store,
		wind.Provider(wind.ProviderProps{Client: queryClient}, appContent()),
		components.TerminalStatus(),
	)
})
