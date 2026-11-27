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
				Client: store.Client(),
				OnFinish: func() {
					store.CloseOnboarding()
					if store.GetOnboarding().OfferInit {
						store.AppendNotice("Workspace ready. No AGENTS.md found — generate one with /init.")
					}
					if store.GetSession().Session == nil && store.Client() != nil {
						store.InitSession(context.Background(), store.Client(), store.InitSessionOptions{})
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
		r := command.NewRegistry()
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
	}, []any{commands, skills})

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
			if store.GetApp().CtrlCPending {
				app.Exit(nil)
			} else {
				store.SetCtrlCPending(true)
			}
		} else if store.GetApp().CtrlCPending {
			store.SetCtrlCPending(false)
		}
	})

	trail.UseTimeout(func() {
		if store.GetApp().CtrlCPending {
			store.SetCtrlCPending(false)
		}
	}, CtrlCTimeout, []any{ctrlCPending})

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
					command.SubmitMCPReference(text, attachments...)
					return
				}
				if strings.HasPrefix(text, "/") {
					if err := registry.Execute(text); err != nil {
						// A line no local handler owns may still be a workspace
						// command, skill, or MCP prompt the daemon resolves, so
						// forward it instead of failing locally.
						if errors.Is(err, command.ErrUnknownCommand) {
							store.Send(text, attachments...)
							return
						}
						store.AppendError("Error", err.Error())
					}
					return
				}
				if strings.HasPrefix(text, "!") {
					store.SendCommand(strings.TrimSpace(text[1:]))
					return
				}
				// An MCP reference runs or attaches the referenced item instead of
				// being forwarded to the model as a bare token.
				if command.SubmitMCPReference(text, attachments...) {
					return
				}
				store.Send(text, attachments...)
			},
			OnCancel:    store.Cancel,
			OnCycleMode: func() { _ = store.CycleMode() },
		}),
		components.Slot(),
		components.Tasks(),
		components.DefaultStatusLine(),
	)
})

// App is the root REPL UI component, wrapped in a wind.Provider.
var App = trail.SimpleFC("App", func() trail.Node {
	queryClient := kitex.UseMemo(func() *wind.Client {
		return wind.NewClient()
	}, nil)

	// TerminalStatus mounts beside the app rather than inside it because the
	// onboarding wizard swaps the whole content subtree, and terminal status
	// reporting must survive that swap.
	return kitex.Fragment(
		wind.Provider(wind.ProviderProps{Client: queryClient}, appContent()),
		components.TerminalStatus(),
	)
})
