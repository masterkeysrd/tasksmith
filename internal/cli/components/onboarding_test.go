package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestOnboardingHeaderAnimatesMascotAndShowsWorkspace(t *testing.T) {
	fastMascotAnimation(t)
	st := testStore(t)

	app := testutils.NewApp(
		t,
		controller.Provider(st, WizardHeader.Props(WizardHeaderProps{
			Workspace: "/workspace/example",
			Step:      StepTrust,
		})),
		80,
		24,
	)
	if out := testutils.SurfaceText(app.Backend); !strings.Contains(out, "◥██████████◣") {
		t.Fatalf("setup header did not start with the T:\n%s", out)
	}
	out := app.WaitFor(func(text string) bool { return strings.Contains(text, "█▜▛█") })

	lines := testutils.TrimmedLines(out)
	for i, line := range lines {
		if !strings.Contains(line, "TaskSmith setup") {
			continue
		}

		if i+2 >= len(lines) || !strings.Contains(line, "▜████████▛") || strings.Contains(line, "/workspace/example") ||
			!strings.Contains(lines[i+1], "█▜▛█") || !strings.Contains(lines[i+1], "/workspace/example") ||
			!strings.Contains(lines[i+2], "▟▛▀▀▜▙") {
			t.Fatalf("expected the mascot beside the setup title and workspace on separate rows:\n%s", out)
		}

		return
	}
	t.Fatalf("setup title missing:\n%s", out)
}

func TestOnboardingTrustFailureStaysOnTrustStep(t *testing.T) {
	st := testStore(t)

	st.StartOnboarding(t.TempDir(), api.WorkspaceStatus{}, false)
	t.Cleanup(st.App.Action((*uistate.AppState).CloseOnboarding))

	cli, err := client.New("missing.sock")
	if err != nil {
		t.Fatal(err)
	}
	app := testutils.NewApp(
		t,
		controller.Provider(
			st,
			OnboardingWizard.Props(OnboardingWizardProps{Client: cli, Request: *st.App.Get().Onboarding}),
		),
		100,
		40,
	)
	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(text string) bool { return strings.Contains(text, "Could not trust workspace:") })

	if !strings.Contains(app.Text(), "Trust this folder") {
		t.Fatal("advanced after failed trust request")
	}
}

func TestOnboardingShowsChatGPTBrowserSignIn(t *testing.T) {
	st := testStore(t)
	props := OnboardingWizardProps{}
	draft := onboardingActions{newOnboardingStore(props.Request)}

	picker := testutils.Render(
		t,
		controller.Provider(st, ProviderPickStep.Props(ProviderPickStepProps{
			Draft:  draft,
			Wizard: props,
			State:  OnboardingState{},
		})),
		100,
		30,
	)
	for _, description := range []string{
		"OpenAI",
		"Google GenAI",
		"sign in with ChatGPT",
		"gpt-6.2-sol, gpt-6.3-astra",
		"neon, hydrogen, carbon, argon",
	} {
		if !strings.Contains(picker, description) {
			t.Fatalf("provider picker omitted %q:\n%s", description, picker)
		}
	}

	credentials := testutils.Render(t, controller.Provider(st, CredentialsStep.Props(CredentialsStepProps{
		Draft:  draft,
		Wizard: props,
		State: OnboardingState{
			SelectedProvider: "codex",
			Status: api.WorkspaceStatus{GlobalProviders: []api.ProviderSummary{{
				Name: "codex", AuthType: "oauth2", BrowserAuthLabel: "Continue with ChatGPT",
			}}},
		},
	})), 100, 30)
	if !strings.Contains(credentials, "Continue with ChatGPT") || !strings.Contains(credentials, "Skip for now") ||
		strings.Contains(credentials, "CODEX_TOKEN") {
		t.Fatalf("expected browser sign-in:\n%s", credentials)
	}

	waiting := testutils.Render(
		t,
		controller.Provider(st, OAuthWaiter.Props(OAuthWaiterProps{Draft: draft, Provider: "codex"})),
		100,
		30,
	)
	if !strings.Contains(waiting, "Waiting for Codex authorization in the browser") {
		t.Fatalf("expected browser status:\n%s", waiting)
	}
}

func TestOnboardingShowsTypeSafeDisplayName(t *testing.T) {
	st := testStore(t)
	props := OnboardingWizardProps{}
	draft := onboardingActions{newOnboardingStore(props.Request)}

	app := testutils.NewApp(
		t,
		controller.Provider(st, ProviderPickStep.Props(ProviderPickStepProps{
			Draft:  draft,
			Wizard: props,
			State:  OnboardingState{},
		})),
		100,
		30,
	)
	for range 8 {
		app.Press(key.Key{Code: key.KeyDown})
	}
	app.WaitFor(func(out string) bool { return strings.Contains(out, "TypeSafe") })

	credentials := testutils.Render(
		t,
		controller.Provider(st, CredentialsStep.Props(CredentialsStepProps{
			Draft:  draft,
			Wizard: props,
			State:  OnboardingState{SelectedProvider: "typesafe"},
		})),
		100,
		30,
	)
	if !strings.Contains(credentials, "Configure TypeSafe credentials") {
		t.Fatalf("expected branded credentials title:\n%s", credentials)
	}
}

func TestOnboardingShowsSubscriptionProviders(t *testing.T) {
	st := testStore(t)
	props := OnboardingWizardProps{}
	draft := onboardingActions{newOnboardingStore(props.Request)}

	picker := testutils.Render(
		t,
		controller.Provider(st, ProviderPickStep.Props(ProviderPickStepProps{
			Draft:  draft,
			Wizard: props,
			State:  OnboardingState{Scope: "workspace"},
		})),
		100,
		30,
	)
	for _, tc := range []struct {
		provider, label, description, loginLabel string
	}{
		{"claudecode", "Claude Code", "sign in with Claude on the daemon host", "Continue with Claude"},
		{"github-copilot", "GitHub Copilot", "sign in with GitHub on the daemon host", "Continue with GitHub"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			if !strings.Contains(picker, tc.label) || !strings.Contains(picker, tc.description) {
				t.Fatalf("provider picker omitted %s:\n%s", tc.label, picker)
			}

			credentials := testutils.Render(
				t,
				controller.Provider(st, CredentialsStep.Props(CredentialsStepProps{
					Draft:  draft,
					Wizard: props,
					State: OnboardingState{
						SelectedProvider: tc.provider,
						Status: api.WorkspaceStatus{GlobalProviders: []api.ProviderSummary{{
							Name: tc.provider, AuthType: "oauth2", BrowserAuthLabel: tc.loginLabel,
						}}},
					},
				})),
				100,
				30,
			)
			if !strings.Contains(credentials, "Configure "+tc.label+" Credentials") ||
				!strings.Contains(credentials, tc.loginLabel) ||
				!strings.Contains(credentials, "Opens the browser on the daemon host") ||
				strings.Contains(credentials, "_TOKEN") ||
				strings.Contains(credentials, "API key") {
				t.Fatalf("expected browser-only sign-in for %s:\n%s", tc.label, credentials)
			}

			waiting := testutils.Render(
				t,
				controller.Provider(st, OAuthWaiter.Props(OAuthWaiterProps{Draft: draft, Provider: tc.provider})),
				100,
				30,
			)
			if !strings.Contains(waiting, "Authenticating with "+tc.label) ||
				!strings.Contains(waiting, "Waiting for "+tc.label+" authorization") {
				t.Fatalf("expected branded browser status for %s:\n%s", tc.label, waiting)
			}
		})
	}
}
