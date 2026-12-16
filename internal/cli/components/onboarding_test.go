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

	initial := testutils.Render(
		t,
		controller.Provider(st, WizardHeader.Props(WizardHeaderProps{
			Workspace: "/workspace/example",
			Step:      StepTrust,
		})),
		80,
		24,
	)
	if !strings.Contains(initial, "◥██████████◣") {
		t.Fatalf("setup header did not start with the T:\n%s", initial)
	}

	app := testutils.NewApp(
		t,
		controller.Provider(st, WizardHeader.Props(WizardHeaderProps{
			Workspace: "/workspace/example",
			Step:      StepTrust,
		})),
		80,
		24,
	)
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

func TestOnboardingAttributionStepRenderAndSelection(t *testing.T) {
	st := testStore(t)
	props := OnboardingWizardProps{}
	draft := onboardingActions{newOnboardingStore(uistate.OnboardingRequest{
		Workspace: "/workspace/example",
		Status:    api.WorkspaceStatus{Path: "/workspace/example", IsTrusted: true},
	})}
	draft.GoToStep(StepAttribution)

	out := testutils.Render(
		t,
		controller.Provider(st, AttributionStep.Props(AttributionStepProps{
			Draft:  draft,
			Wizard: props,
			State:  draft.Get(),
		})),
		100,
		30,
	)

	for _, want := range []string{
		"Git commit & PR attribution",
		"Saved to ~/.config/tasksmith/settings.json — disable now or edit anytime.",
		"Preview when enabled:",
		api.DefaultCommitAttribution,
		api.DefaultPRAttribution,
		"Yes, include attribution (default)",
		"Append the trailer and PR footer above",
		"No, disable attribution",
		"Keep commits and PRs unattributed",
		"esc back",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("AttributionStep missing %q:\n%s", want, out)
		}
	}

	if strings.Contains(out, "…") {
		t.Fatalf("AttributionStep truncated text at 100 columns:\n%s", out)
	}

	lines := testutils.TrimmedLines(out)
	commitLine := -1
	prLine := -1

	for i, line := range lines {
		if strings.Contains(line, "Commit:") && strings.Contains(line, api.DefaultCommitAttribution) {
			commitLine = i
		}

		if strings.Contains(line, "PR:") && strings.Contains(line, api.DefaultPRAttribution) {
			prLine = i
		}
	}

	if commitLine < 0 || prLine < 0 || commitLine == prLine {
		t.Fatalf("expected Commit and PR preview rows on separate lines (commit=%d, pr=%d):\n%s",
			commitLine, prLine, out)
	}

	// Selecting the second option (Down + Enter) disables attribution and advances to ReviewStep.
	app := testutils.NewApp(
		t,
		controller.Provider(st, AttributionStep.Props(AttributionStepProps{
			Draft:  draft,
			Wizard: props,
			State:  draft.Get(),
		})),
		100,
		30,
	)
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyEnter})

	if draft.Get().AttributionEnabled {
		t.Fatal("expected selecting disable option to set AttributionEnabled=false")
	}

	if draft.Get().Step != StepReview {
		t.Fatalf("expected StepReview after selecting attribution option, got %v", draft.Get().Step)
	}

	reviewOut := testutils.Render(
		t,
		controller.Provider(st, ReviewStep.Props(ReviewStepProps{
			AppStore: st,
			Draft:    draft,
			Wizard:   props,
			State:    draft.Get(),
		})),
		100,
		30,
	)

	if !strings.Contains(reviewOut, "settings.json (attribution: disabled)") {
		t.Fatalf("ReviewStep missing attribution summary:\n%s", reviewOut)
	}

	if !strings.Contains(reviewOut, "esc back") {
		t.Fatalf("ReviewStep missing esc back hint:\n%s", reviewOut)
	}

	reviewLines := testutils.TrimmedLines(reviewOut)
	permLine := -1
	attrLine := -1

	for i, line := range reviewLines {
		if strings.Contains(line, "permissions.json") {
			permLine = i
		}

		if strings.Contains(line, "settings.json (attribution: disabled)") {
			attrLine = i
		}
	}

	if permLine < 0 || attrLine < 0 || permLine == attrLine {
		t.Fatalf("expected ReviewStep summary entries on separate rows (perm=%d, attr=%d):\n%s",
			permLine, attrLine, reviewOut)
	}

	// Re-running setup when already disabled highlights No as current.
	disabledDraft := onboardingActions{newOnboardingStore(uistate.OnboardingRequest{
		Workspace: "/workspace/example",
		Status: api.WorkspaceStatus{
			Path:        "/workspace/example",
			IsTrusted:   true,
			Attribution: api.DisabledAttributionSettings(),
		},
	})}

	disabledOut := testutils.Render(
		t,
		controller.Provider(st, AttributionStep.Props(AttributionStepProps{
			Draft:  disabledDraft,
			Wizard: props,
			State:  disabledDraft.Get(),
		})),
		100,
		30,
	)
	if !strings.Contains(disabledOut, "No, disable attribution (current)") {
		t.Fatalf("AttributionStep did not mark disabled as current:\n%s", disabledOut)
	}
}

func TestOnboardingWizardLiveNavigation(t *testing.T) {
	t.Run("workspace scope forward and back with Esc", func(t *testing.T) {
		st := testStore(t)
		exited := false
		req := uistate.OnboardingRequest{
			ID:         1,
			Workspace:  "/workspace/example",
			IsSetupCmd: true,
			Status: api.WorkspaceStatus{
				Path:      "/workspace/example",
				IsTrusted: true,
				GlobalProviders: []api.ProviderSummary{
					{Name: "anthropic", HasKey: true},
				},
			},
		}

		app := testutils.NewApp(
			t,
			controller.Provider(st, OnboardingWizard.Props(OnboardingWizardProps{
				Request: req,
				OnExit: func() {
					exited = true
				},
			})),
			100,
			40,
		)

		out := app.Text()
		if !strings.Contains(out, "How should this workspace connect to models?") ||
			!strings.Contains(out, "esc cancel") {
			t.Fatalf("expected ProviderSourceStep with esc cancel hint, got:\n%s", out)
		}

		// Down + Enter selects workspace scope -> ProviderPickStep.
		app.Press(key.Key{Code: key.KeyDown})

		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Choose a provider") || !strings.Contains(out, "esc back") {
			t.Fatalf("expected ProviderPickStep with esc back hint, got:\n%s", out)
		}

		// Enter (configured anthropic) -> ModeStep.
		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Default permission mode") || !strings.Contains(out, "esc back") {
			t.Fatalf("expected ModeStep with esc back hint, got:\n%s", out)
		}

		// Enter -> ToolsStep.
		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Which tools can agents use?") || !strings.Contains(out, "esc back") {
			t.Fatalf("expected ToolsStep with esc back hint, got:\n%s", out)
		}

		// Enter -> AttributionStep.
		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Git commit & PR attribution") || !strings.Contains(out, "esc back") {
			t.Fatalf("expected AttributionStep with esc back hint, got:\n%s", out)
		}

		// Enter -> ReviewStep.
		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Ready to write") || !strings.Contains(out, "esc back") {
			t.Fatalf("expected ReviewStep with esc back hint, got:\n%s", out)
		}

		// Esc walks back: Review -> Attribution -> Tools -> Mode -> ProviderPick -> ProviderSource.
		for _, want := range []string{
			"Git commit & PR attribution",
			"Which tools can agents use?",
			"Default permission mode",
			"Choose a provider",
			"How should this workspace connect to models?",
		} {
			out = app.Press(key.Key{Code: key.KeyEscape})
			if !strings.Contains(out, want) {
				t.Fatalf("expected Esc to return to %q, got:\n%s", want, out)
			}
		}

		if exited {
			t.Fatal("OnExit called before reaching first step")
		}

		if !strings.Contains(out, "esc cancel") {
			t.Fatalf("expected first step to show esc cancel after returning, got:\n%s", out)
		}

		// Esc on first step calls OnExit.
		app.Press(key.Key{Code: key.KeyEscape})

		if !exited {
			t.Fatal("expected Esc on first step to invoke OnExit")
		}
	})

	t.Run("user scope forward and back with Esc and Backspace", func(t *testing.T) {
		st := testStore(t)
		req := uistate.OnboardingRequest{
			ID:         2,
			Workspace:  "/workspace/example",
			IsSetupCmd: false,
			Status: api.WorkspaceStatus{
				Path:      "/workspace/example",
				IsTrusted: true,
				GlobalProviders: []api.ProviderSummary{
					{Name: "anthropic", HasKey: true},
				},
			},
		}

		app := testutils.NewApp(
			t,
			controller.Provider(st, OnboardingWizard.Props(OnboardingWizardProps{
				Request: req,
			})),
			100,
			40,
		)

		out := app.Text()
		if !strings.Contains(out, "esc exit") {
			t.Fatalf("expected startup onboarding first step to show esc exit, got:\n%s", out)
		}

		// Enter selects global (user scope) -> ModeStep -> AttributionStep (Tools skipped) -> ReviewStep.
		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Default permission mode") {
			t.Fatalf("expected ModeStep, got:\n%s", out)
		}

		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Git commit & PR attribution") {
			t.Fatalf("expected AttributionStep (skipping Tools), got:\n%s", out)
		}

		out = app.Press(key.Key{Code: key.KeyEnter})
		if !strings.Contains(out, "Ready to write") {
			t.Fatalf("expected ReviewStep, got:\n%s", out)
		}

		// Backspace returns Review -> Attribution.
		out = app.Press(key.Key{Code: key.KeyBackspace})
		if !strings.Contains(out, "Git commit & PR attribution") {
			t.Fatalf("expected Backspace to return to AttributionStep, got:\n%s", out)
		}

		// Esc returns Attribution -> Mode.
		out = app.Press(key.Key{Code: key.KeyEscape})
		if !strings.Contains(out, "Default permission mode") {
			t.Fatalf("expected Esc to return to ModeStep, got:\n%s", out)
		}

		// Backspace returns Mode -> ProviderSource.
		out = app.Press(key.Key{Code: key.KeyBackspace})
		if !strings.Contains(out, "How should this workspace connect to models?") {
			t.Fatalf("expected Backspace to return to ProviderSourceStep, got:\n%s", out)
		}
	})
}
