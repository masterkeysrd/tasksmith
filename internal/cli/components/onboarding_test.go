package components

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func mockOnboardingClient(t *testing.T, handler func(req *http.Request) (*http.Response, error)) *client.Client {
	t.Helper()

	cli, err := client.New(
		"mock.sock",
		client.WithCWD("/workspace/example"),
		client.WithHTTPClient(&http.Client{Transport: roundTripFunc(handler)}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	return cli
}

func jsonOKResponse(body any) *http.Response {
	raw, _ := json.Marshal(body)

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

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
		"API key (OPENAI_API_KEY)",
		"Google GenAI",
		"API key (GOOGLE_API_KEY)",
		"Continue with ChatGPT (browser sign-in)",
	} {
		if !strings.Contains(picker, description) {
			t.Fatalf("provider picker omitted %q:\n%s", description, picker)
		}
	}

	if strings.Contains(picker, "✓ running") {
		t.Fatalf("provider picker must not fabricate ollama running status:\n%s", picker)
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
		{"claudecode", "Claude Code", "Continue with Claude (browser sign-in)", "Continue with Claude"},
		{"github-copilot", "GitHub Copilot", "Continue with GitHub (browser sign-in)", "Continue with GitHub"},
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

	if !strings.Contains(reviewOut, "Attribution:") || !strings.Contains(reviewOut, "disabled") {
		t.Fatalf("ReviewStep missing attribution summary:\n%s", reviewOut)
	}

	if !strings.Contains(reviewOut, "esc back") {
		t.Fatalf("ReviewStep missing esc back hint:\n%s", reviewOut)
	}

	reviewLines := testutils.TrimmedLines(reviewOut)
	permLine := -1
	settingsLine := -1

	for i, line := range reviewLines {
		if strings.Contains(line, "permissions.json") {
			permLine = i
		}

		if strings.Contains(line, "settings.json") {
			settingsLine = i
		}
	}

	if permLine < 0 || settingsLine < 0 || permLine == settingsLine {
		t.Fatalf("expected ReviewStep file entries on separate rows (perm=%d, settings=%d):\n%s",
			permLine, settingsLine, reviewOut)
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

		// Down twice + Enter selects workspace scope -> ProviderPickStep.
		app.Press(key.Key{Code: key.KeyDown})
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
		if !strings.Contains(out, "Review & save") || !strings.Contains(out, "esc back") {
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
		if !strings.Contains(out, "Review & save") {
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

	t.Run("add new global provider option opens ProviderPickStep with user scope", func(t *testing.T) {
		st := testStore(t)
		req := uistate.OnboardingRequest{
			ID:         3,
			Workspace:  "/workspace/example",
			IsSetupCmd: true,
			Status: api.WorkspaceStatus{
				Path:      "/workspace/example",
				IsTrusted: true,
				GlobalProviders: []api.ProviderSummary{
					{Name: "anthropic", HasKey: true, AuthType: "bearer", AuthEnv: "ANTHROPIC_API_KEY"},
					{Name: "openai", HasKey: false, AuthType: "bearer", AuthEnv: "OPENAI_API_KEY"},
				},
			},
		}

		app := testutils.NewApp(
			t,
			controller.Provider(st, OnboardingWizard.Props(OnboardingWizardProps{Request: req})),
			100,
			40,
		)

		out := app.Text()
		if !strings.Contains(out, "Add a new global provider") {
			t.Fatalf("expected Add a new global provider option:\n%s", out)
		}

		app.Press(key.Key{Code: key.KeyDown})
		out = app.Press(key.Key{Code: key.KeyEnter})

		if !strings.Contains(out, "Choose a provider") ||
			!strings.Contains(out, "Scope: [User] · Workspace · Project") {
			t.Fatalf("expected ProviderPickStep with user scope strip:\n%s", out)
		}

		if strings.Contains(out, "╭") || strings.Contains(out, "╰") {
			t.Fatalf("WizardHeader should be borderless to avoid double chrome:\n%s", out)
		}

		if !strings.Contains(out, "✓ Trust ─ ● Provider ─ ○ Mode ─ ○ Attribution ─ ○ Review") {
			t.Fatalf("expected tri-state user-scope breadcrumbs (omitting Tools):\n%s", out)
		}

		if !strings.Contains(out, "✓ key detected") {
			t.Fatalf("expected live key status on anthropic:\n%s", out)
		}
	})
}

func TestOnboardingAPIKeyCredentialsVerificationAndSkip(t *testing.T) {
	st := testStore(t)

	var verifyCalls int
	cli := mockOnboardingClient(t, func(req *http.Request) (*http.Response, error) {
		verifyCalls++

		var body api.VerifyProviderRequest
		_ = json.NewDecoder(req.Body).Decode(&body)

		if body.APIKey == "sk-bad" {
			return jsonOKResponse(api.VerifyProviderResponse{
				Valid:        false,
				ErrorMessage: "Invalid API key (401)",
			}), nil
		}

		return jsonOKResponse(api.VerifyProviderResponse{
			Valid:       true,
			ModelsCount: 3,
		}), nil
	})

	req := uistate.OnboardingRequest{
		ID:         10,
		Workspace:  "/workspace/example",
		IsSetupCmd: true,
		Status: api.WorkspaceStatus{
			Path:      "/workspace/example",
			IsTrusted: true,
			GlobalProviders: []api.ProviderSummary{
				{Name: "openai", AuthType: "bearer", AuthEnv: "OPENAI_API_KEY", Models: []string{"gpt-5"}},
			},
		},
	}

	draft := onboardingActions{newOnboardingStore(req)}
	draft.SetOnboardingProvider("openai")
	draft.GoToStep(StepCredentials)

	app := testutils.NewApp(
		t,
		controller.Provider(st, CredentialsStep.Props(CredentialsStepProps{
			Draft:  draft,
			Wizard: OnboardingWizardProps{Client: cli, Request: req},
			State:  draft.Get(),
		})),
		100,
		30,
	)

	out := app.Text()
	for _, want := range []string{
		"Configure OpenAI credentials",
		"OPENAI_API_KEY",
		"Verify & continue",
		"Skip for now",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("APIKeyCredentialsStep missing %q:\n%s", want, out)
		}
	}

	// Empty submit displays validation error and stays on step.
	out = app.Press(key.Key{Code: key.KeyEnter})
	if !strings.Contains(out, "Enter an API key for OpenAI") {
		t.Fatalf("expected missing key error:\n%s", out)
	}

	if draft.Get().Step != StepCredentials {
		t.Fatalf("expected to stay on StepCredentials, got %v", draft.Get().Step)
	}

	// Bad key fails verification asynchronously and stays on step with error.
	app.Type("sk-bad")
	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(text string) bool { return strings.Contains(text, "Invalid API key (401)") })

	if draft.Get().Step != StepCredentials {
		t.Fatalf("expected failed verification to stay on StepCredentials, got %v", draft.Get().Step)
	}

	// Ctrl+S skips verification and advances to StepMode.
	app.Press(key.Key{Code: 's', Mod: key.ModCtrl})

	if draft.Get().Step != StepMode {
		t.Fatalf("expected ctrl+s to advance to StepMode, got %v", draft.Get().Step)
	}

	// Valid key verifies and advances to StepMode.
	draft2 := onboardingActions{newOnboardingStore(req)}
	draft2.SetOnboardingProvider("openai")
	draft2.GoToStep(StepCredentials)

	app2 := testutils.NewApp(
		t,
		controller.Provider(st, CredentialsStep.Props(CredentialsStepProps{
			Draft:  draft2,
			Wizard: OnboardingWizardProps{Client: cli, Request: req},
			State:  draft2.Get(),
		})),
		100,
		30,
	)
	app2.Type("sk-good")
	app2.Press(key.Key{Code: key.KeyEnter})
	app2.WaitFor(func(_ string) bool { return draft2.Get().Step == StepMode })

	if draft2.Get().APIKey != "sk-good" || verifyCalls < 2 {
		t.Fatalf("expected verified key saved, got key=%q calls=%d", draft2.Get().APIKey, verifyCalls)
	}
}

func TestOnboardingOllamaCredentialsStep(t *testing.T) {
	st := testStore(t)

	cli := mockOnboardingClient(t, func(req *http.Request) (*http.Response, error) {
		return jsonOKResponse(api.VerifyProviderResponse{
			Valid:        false,
			ErrorMessage: "connection refused on localhost:11434",
		}), nil
	})

	req := uistate.OnboardingRequest{
		ID:         11,
		Workspace:  "/workspace/example",
		IsSetupCmd: true,
		Status: api.WorkspaceStatus{
			Path:      "/workspace/example",
			IsTrusted: true,
			GlobalProviders: []api.ProviderSummary{
				{Name: "ollama", AuthType: "none"},
			},
		},
	}

	draft := onboardingActions{newOnboardingStore(req)}
	draft.SetOnboardingProvider("ollama")
	draft.GoToStep(StepCredentials)

	app := testutils.NewApp(
		t,
		controller.Provider(st, CredentialsStep.Props(CredentialsStepProps{
			Draft:  draft,
			Wizard: OnboardingWizardProps{Client: cli, Request: req},
			State:  draft.Get(),
		})),
		100,
		30,
	)

	out := app.Text()
	if !strings.Contains(out, "Configure Ollama") || !strings.Contains(out, defaultOllamaEndpoint) {
		t.Fatalf("expected Ollama endpoint prompt:\n%s", out)
	}

	// Failed connection check stays on step and surfaces error.
	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(text string) bool { return strings.Contains(text, "connection refused") })

	if draft.Get().Step != StepCredentials {
		t.Fatalf("expected failed Ollama probe to stay on StepCredentials, got %v", draft.Get().Step)
	}

	// Ctrl+S skips test and advances to StepMode.
	app.Press(key.Key{Code: 's', Mod: key.ModCtrl})

	if draft.Get().Step != StepMode {
		t.Fatalf("expected ctrl+s to skip Ollama test and advance to StepMode, got %v", draft.Get().Step)
	}
}

func TestOnboardingCustomProviderStepAndReview(t *testing.T) {
	st := testStore(t)
	req := uistate.OnboardingRequest{
		ID:         12,
		Workspace:  "/workspace/example",
		IsSetupCmd: true,
		Status:     api.WorkspaceStatus{Path: "/workspace/example", IsTrusted: true},
	}

	draft := onboardingActions{newOnboardingStore(req)}
	draft.SetOnboardingProvider("custom")
	draft.GoToStep(StepCredentials)

	app := testutils.NewApp(
		t,
		controller.Provider(st, CredentialsStep.Props(CredentialsStepProps{
			Draft:  draft,
			Wizard: OnboardingWizardProps{Request: req},
			State:  draft.Get(),
		})),
		100,
		36,
	)

	// Initial focus indicator sits exclusively on Name and renders no box borders.
	initial := app.Text()
	if !strings.Contains(initial, "❯ Name") ||
		strings.Contains(initial, "❯ Provider type") ||
		strings.Contains(initial, "◀ [openai] ▶") ||
		strings.Contains(initial, "┌") ||
		strings.Contains(initial, "└") {
		t.Fatalf("expected borderless form with initial focus on Name only:\n%s", initial)
	}

	// Empty submit validates name.
	out := app.Press(key.Key{Code: key.KeyEnter})
	if !strings.Contains(out, "provider name is required") {
		t.Fatalf("expected name validation error:\n%s", out)
	}

	// Type name -> Tab to Type (indicator + active pill arrows appear) -> Right selects anthropic.
	app.Type("my-proxy")

	onType := app.Press(key.Key{Code: key.KeyTab})
	if !strings.Contains(onType, "❯ Provider type") ||
		!strings.Contains(onType, "(←/→ to change)") ||
		!strings.Contains(onType, "◀ [openai] ▶") ||
		strings.Contains(onType, "❯ Name") {
		t.Fatalf("expected clear focus cue on Provider type:\n%s", onType)
	}

	onAnthropic := app.Press(key.Key{Code: key.KeyRight})
	if !strings.Contains(onAnthropic, "◀ [anthropic] ▶") {
		t.Fatalf("expected Right arrow to update focused provider type:\n%s", onAnthropic)
	}

	onEndpoint := app.Press(key.Key{Code: key.KeyDown})
	if !strings.Contains(onEndpoint, "❯ Endpoint") || strings.Contains(onEndpoint, "◀ [anthropic] ▶") {
		t.Fatalf("expected Down arrow to move focus to Endpoint:\n%s", onEndpoint)
	}

	// Up / Ctrl+P and Ctrl+N also move focus between form fields.
	backToType := app.Press(key.Key{Code: 'p', Mod: key.ModCtrl})
	if !strings.Contains(backToType, "❯ Provider type") {
		t.Fatalf("expected Ctrl+P to move focus back to Provider type:\n%s", backToType)
	}

	onEndpoint = app.Press(key.Key{Code: 'n', Mod: key.ModCtrl})
	if !strings.Contains(onEndpoint, "❯ Endpoint") {
		t.Fatalf("expected Ctrl+N to move focus to Endpoint:\n%s", onEndpoint)
	}

	app.Type("https://proxy.example.com/v1")
	app.Press(key.Key{Code: key.KeyTab})
	app.Press(key.Key{Code: key.KeyTab})
	app.Type("sk-proxy")
	app.Press(key.Key{Code: key.KeyEnter})

	saved := draft.Get()
	if saved.Step != StepMode ||
		saved.SelectedProvider != "my-proxy" ||
		saved.ProviderType != "anthropic" ||
		saved.Endpoint != "https://proxy.example.com/v1" ||
		saved.AuthEnv != "MY_PROXY_API_KEY" ||
		saved.APIKey != "sk-proxy" {
		t.Fatalf("unexpected custom provider state after submit: %+v\nrendered:\n%s", saved, app.Text())
	}

	reviewOut := testutils.Render(
		t,
		controller.Provider(st, ReviewStep.Props(ReviewStepProps{
			AppStore: st,
			Draft:    draft,
			Wizard:   OnboardingWizardProps{Request: req},
			State:    saved,
		})),
		100,
		30,
	)
	for _, want := range []string{
		"Review & save",
		"my-proxy (anthropic)",
		"https://proxy.example.com/v1",
		"API key → MY_PROXY_API_KEY",
		"my-proxy.provider.yaml",
	} {
		if !strings.Contains(reviewOut, want) {
			t.Fatalf("ReviewStep missing %q:\n%s", want, reviewOut)
		}
	}
}

func TestOnboardingOAuthWaiterPasteCallback(t *testing.T) {
	st := testStore(t)

	var gotCallback string
	cli := mockOnboardingClient(t, func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/auth/callback") {
			var body api.ProviderAuthCallbackRequest
			_ = json.NewDecoder(req.Body).Decode(&body)
			gotCallback = body.CallbackURL

			return jsonOKResponse(api.ProviderAuthResponse{
				Provider: "antigravity",
				Status:   "authenticated",
				Account:  "dev@example.com",
			}), nil
		}

		return jsonOKResponse(api.ProviderAuthResponse{
			Provider: "antigravity",
			Status:   "authorizing",
		}), nil
	})

	req := uistate.OnboardingRequest{
		ID:         13,
		Workspace:  "/workspace/example",
		IsSetupCmd: true,
		Status:     api.WorkspaceStatus{Path: "/workspace/example", IsTrusted: true},
	}

	draft := onboardingActions{newOnboardingStore(req)}
	draft.SetOnboardingProvider("antigravity")
	draft.SetOnboardingOAuth("authorizing", "https://accounts.example.com/auth", "", "")

	app := testutils.NewApp(
		t,
		controller.Provider(st, OAuthWaiter.Props(OAuthWaiterProps{
			Draft:        draft,
			Client:       cli,
			Provider:     "antigravity",
			OAuthAuthURL: "https://accounts.example.com/auth",
		})),
		100,
		30,
	)

	out := app.Text()
	for _, want := range []string{
		"Authenticating with Antigravity",
		"https://accounts.example.com/auth",
		"URL >",
		"ctrl+y Copy URL",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("OAuthWaiter missing %q:\n%s", want, out)
		}
	}

	app.Type("http://127.0.0.1:8080/cb?code=xyz")
	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(_ string) bool { return draft.Get().Step == StepMode })

	if gotCallback != "http://127.0.0.1:8080/cb?code=xyz" || draft.Get().OAuthAccount != "dev@example.com" {
		t.Fatalf("unexpected callback state: cb=%q account=%q", gotCallback, draft.Get().OAuthAccount)
	}
}

func TestOnboardingToolsStepGroupedAndCount(t *testing.T) {
	st := testStore(t)
	draft := onboardingActions{newOnboardingStore(uistate.OnboardingRequest{
		Workspace: "/workspace/example",
		Status:    api.WorkspaceStatus{Path: "/workspace/example", IsTrusted: true},
	})}
	draft.SetOnboardingScope("workspace")
	draft.ToggleOnboardingTool("bash")

	out := testutils.Render(
		t,
		controller.Provider(st, ToolsStep.Props(ToolsStepProps{
			Draft:  draft,
			Wizard: OnboardingWizardProps{},
			State:  draft.Get(),
		})),
		100,
		30,
	)

	for _, want := range []string{
		"Which tools can agents use?",
		"15 enabled · 1 disabled",
		"Read",
		"[x] view",
		"Write",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("ToolsStep missing %q:\n%s", want, out)
		}
	}

	if strings.Contains(out, "Group: Read") {
		t.Fatalf("ToolsStep should use group headers instead of repeating 'Group: Read':\n%s", out)
	}
}

func TestOnboardingReviewStepSavingSpinnerAndLock(t *testing.T) {
	st := testStore(t)

	release := make(chan struct{})
	var initCalls atomic.Int32

	cli := mockOnboardingClient(t, func(_ *http.Request) (*http.Response, error) {
		initCalls.Add(1)
		<-release

		return jsonOKResponse(api.InitWorkspaceResponse{Status: "ok"}), nil
	})

	req := uistate.OnboardingRequest{
		ID:         14,
		Workspace:  "/workspace/example",
		IsSetupCmd: true,
		Status:     api.WorkspaceStatus{Path: "/workspace/example", IsTrusted: true},
	}

	draft := onboardingActions{newOnboardingStore(req)}
	draft.SetOnboardingProvider("openai")
	draft.SetOnboardingCredentials("sk-save", "", "bearer", "OPENAI_API_KEY")
	draft.GoToStep(StepMode)
	draft.GoToStep(StepReview)

	finished := make(chan bool, 1)
	app := testutils.NewApp(
		t,
		controller.Provider(st, ReviewStep.Props(ReviewStepProps{
			AppStore: st,
			Draft:    draft,
			Wizard: OnboardingWizardProps{
				Client:  cli,
				Request: req,
				OnFinish: func(offerInit bool) {
					finished <- offerInit
				},
			},
			State: draft.Get(),
		})),
		100,
		30,
	)

	initial := app.Text()
	for _, want := range []string{
		"Review & save",
		"OpenAI",
		"API key → OPENAI_API_KEY",
		"enter Save & start",
	} {
		if !strings.Contains(initial, want) {
			t.Fatalf("ReviewStep missing %q:\n%s", want, initial)
		}
	}

	// Pressing Enter starts saving: spinner appears, Keyboard hint hides, and Esc/Enter are locked out.
	app.Press(key.Key{Code: key.KeyEnter})
	saving := app.WaitFor(func(text string) bool {
		return strings.Contains(text, "Saving configuration…")
	})

	if strings.Contains(saving, "enter Save & start") || strings.Contains(saving, "esc back") {
		t.Fatalf("expected action bindings hidden while saving:\n%s", saving)
	}

	app.Press(key.Key{Code: key.KeyEscape})
	app.Press(key.Key{Code: key.KeyEnter})

	if draft.Get().Step != StepReview {
		t.Fatalf("Esc must not navigate away while saving, got step %v", draft.Get().Step)
	}

	app.WaitFor(func(_ string) bool {
		return initCalls.Load() >= 1
	})

	if got := initCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 init request while locked, got %d", got)
	}

	close(release)
	app.WaitFor(func(_ string) bool { return len(finished) > 0 })
}
