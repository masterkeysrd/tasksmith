package components

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/loom/auth"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// OnboardingWizardProps configures the interactive onboarding wizard.
type OnboardingWizardProps struct {
	Client   *client.Client
	Request  uistate.OnboardingRequest
	OnFinish func(offerInit bool)
	OnExit   func()
}

// OnboardingWizard renders the multi-step onboarding/setup wizard matching §4.
func OnboardingWizard(props OnboardingWizardProps) kitex.Node {
	return onboardingWizardFC.Props(props)
}

var onboardingWizardFC = kitex.FC("OnboardingWizard", func(props OnboardingWizardProps) kitex.Node {
	sheet := styles.Use(newOnboardingStyles)
	appStore := controller.Use()
	obStore := kitex.UseMemo(func() *kites.Store[OnboardingState] {
		return newOnboardingStore(props.Request)
	}, props.Request)
	st := onboardingActions{obStore}
	state := kites.Use(obStore, func(s OnboardingState) OnboardingState { return s })
	step := state.Step
	active := state.Active
	trustError, setTrustError := kitex.UseState("")

	if !active {
		return nil
	}

	frame := wizardHeader(state.Workspace, step, sheet)

	var content kitex.Node

	switch step {
	case StepTrust:
		content = renderTrustStep(appStore, st, props, state, setTrustError)
		if trustError() != "" {
			content = kitex.Fragment(kitex.Span.Style(
				sheet.error, kitex.Text(trustError())), content)
		}
	case StepProviderSrc:
		content = renderProviderSrcStep(st, props)
	case StepProviderPick:
		content = renderProviderPickStep(st, props, state)
	case StepCredentials:
		content = renderCredentialsStep(st, props, state)
	case StepMode:
		content = renderModeStep(st, props)
	case StepTools:
		content = renderToolsStep(st, props, state)
	case StepReview:
		content = renderReviewStep(appStore, st, props, state, sheet)
	default:
		content = nil
	}

	return kitex.Box.Style(
		sheet.root,
		frame,
		content,
	)
})

func renderWizardHeader(wsPath string, step OnboardingStep, scheme *theme.Scheme) kitex.Node {
	return wizardHeader(wsPath, step, newOnboardingStyles(scheme))
}

func wizardHeader(wsPath string, step OnboardingStep, sheet onboardingStyles) kitex.Node {
	shortPath := ShortenHomePath(wsPath)

	stepIndex := 0

	switch step {
	case StepTrust:
		stepIndex = 0
	case StepProviderSrc, StepProviderPick, StepCredentials:
		stepIndex = 1
	case StepMode:
		stepIndex = 2
	case StepTools:
		stepIndex = 3
	case StepReview:
		stepIndex = 4
	}

	labels := []string{"Trust", "Provider", "Mode", "Tools", "Review"}
	breadcrumbs := kitex.Map(labels, func(label string, i int) kitex.Node {
		dot := "○ "
		if i <= stepIndex {
			dot = "● "
		}

		return kitex.Fragment(
			kitex.If(i > 0, func() kitex.Node { return kitex.Span.Style(sheet.muted, kitex.Text(" ─ ")) }),
			kitex.Span.Style(sheet.muted.When(i <= stepIndex, sheet.accent), kitex.Text(dot)),
			kitex.Span.Style(sheet.primary, kitex.Text(label)),
		)
	})
	titleBar := kitex.Box.Style(
		sheet.titleBar,
		animatedMascot(mascotIdleWait),
		kitex.Box.Style(
			sheet.column,
			kitex.Box(kitex.BoxProps{}, kitex.Span.Style(
				sheet.title, kitex.Text("TaskSmith setup"))),
			kitex.Box(kitex.BoxProps{}, kitex.Span.Style(
				sheet.muted, kitex.Text(shortPath))),
		),
	)

	return kitex.Box.Style(
		sheet.header,
		titleBar,
		kitex.Box.Style(
			sheet.row, breadcrumbs),
	)
}

func renderTrustStep(
	appStore *controller.Controller,
	st onboardingActions,
	props OnboardingWizardProps,
	state OnboardingState,
	setError func(string),
) kitex.Node {
	return TrustPrompt(TrustPromptProps{
		Status: toTrustStatus(state.Status),
		OnSelect: func(decision TrustDecision) {
			ctx := context.Background()

			switch decision {
			case TrustDecisionFolder, TrustDecisionParent:
				scope := api.TrustScopeFolder
				if decision == TrustDecisionParent {
					scope = api.TrustScopeParent
				}

				if err := appStore.TrustWorkspace(ctx, props.Client, scope, state.Status); err != nil {
					setError("Could not trust workspace: " + err.Error())
					return
				}
				setError("")
				nextStepAfterTrust(st, state, appStore.App.Action((*uistate.AppState).CloseOnboarding))
			case TrustDecisionRestricted:
				// Proceed into restricted mode session
				if props.OnFinish != nil {
					props.OnFinish(false)
				}
			case TrustDecisionExit:
				if props.OnExit != nil {
					props.OnExit()
				}
			}
		},
		OnCancel: func() {
			if props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

func nextStepAfterTrust(st onboardingActions, state OnboardingState, closeWizard func()) {
	switch {
	case state.Status.IsConfigured:
		if len(state.Status.MissingCredentials) > 0 {
			st.GoToStep(StepCredentials)
		} else {
			closeWizard()
		}
	case len(state.Status.GlobalProviders) > 0:
		st.GoToStep(StepProviderSrc)
	default:
		st.GoToStep(StepProviderPick)
	}
}

func renderProviderSrcStep(st onboardingActions, props OnboardingWizardProps) kitex.Node {
	options := []uicomponents.Option{
		{
			Value:       "global",
			Label:       "Use my global providers",
			Description: "Nothing provider-related is written to the repo (recommended)",
		},
		{
			Value:       "workspace",
			Label:       "Configure a provider for this workspace",
			Description: "Writes .agents/providers/ + WORKSPACE.md (shared with team)",
		},
		{
			Value:       "project",
			Label:       "Configure a provider for this project only",
			Description: "Writes <project>/.agents/providers/ (monorepo subproject)",
		},
	}

	return Picker(PickerProps{
		Title:    "How should this workspace connect to models?",
		Subtitle: "Choose how to configure model providers for this directory.",
		Options:  options,
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓", Label: "navigate"},
			{Key: "enter", Label: "select"},
			{Key: "esc", Label: "back"},
		},
		OnSelect: func(opt uicomponents.Option) {
			switch opt.Value {
			case "global":
				st.SetOnboardingScope("user")
				st.GoToStep(StepMode)
			case "project":
				st.SetOnboardingScope("project")
				st.GoToStep(StepProviderPick)
			default:
				st.SetOnboardingScope("workspace")
				st.GoToStep(StepProviderPick)
			}
		},
		OnCancel: func() {
			if !st.GoBack() && props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

func renderProviderPickStep(st onboardingActions, props OnboardingWizardProps, state OnboardingState) kitex.Node {
	presetList := []struct {
		name string
		desc string
	}{
		{"anthropic", "claude-sonnet-5-5, opus-5-5, haiku-5-5"},
		{"openai", "gpt-6.2-sol, gpt-6.2-astra"},
		{"codex", "sign in with ChatGPT"},
		{"claudecode", "sign in with Claude on the daemon host"},
		{"github-copilot", "sign in with GitHub on the daemon host"},
		{"google-genai", "neon, hydrogen, carbon, argon"},
		{"antigravity", "gemini via Cloud Code"},
		{"ollama", "local models (http://localhost:11434)"},
		{"typesafe", "jev-latest"},
		{"custom", "Custom endpoint…"},
	}

	var options []uicomponents.Option

	for _, p := range presetList {
		status := ""
		if summary := state.ProviderSummary(p.name); summary != nil && summary.HasKey {
			status = "✓ key detected"

			if summary.AuthType == "oauth2" {
				if summary.Account != "" {
					status = fmt.Sprintf("✓ %s", summary.Account)
				} else {
					status = "✓ OAuth authenticated"
				}
			}
		} else if p.name == "ollama" {
			status = "✓ running"
		}

		opt := uicomponents.Option{
			Value:       p.name,
			Label:       ProviderDisplayName(p.name, ""),
			Description: p.desc,
		}
		if status != "" {
			opt.Description = fmt.Sprintf("%s    [%s]", p.desc, status)
		}
		options = append(options, opt)
	}

	scopeHint := fmt.Sprintf("Scope: [%s]  (tab to change)", state.Scope)

	return Picker(PickerProps{
		Title:    "Choose a provider",
		Subtitle: scopeHint,
		Options:  options,
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓", Label: "navigate"},
			{Key: "tab", Label: "cycle scope"},
			{Key: "enter", Label: "select"},
			{Key: "esc", Label: "back"},
		},
		Keys: map[string]func(uicomponents.Option){
			"tab": func(_ uicomponents.Option) {
				switch state.Scope {
				case "user":
					st.SetOnboardingScope("workspace")
				case "workspace":
					st.SetOnboardingScope("project")
				default:
					st.SetOnboardingScope("user")
				}
			},
		},
		OnSelect: func(opt uicomponents.Option) {
			st.SetOnboardingProvider(opt.Value)
			summary := state.ProviderSummary(opt.Value)

			isOAuth := (summary != nil && summary.AuthType == "oauth2") || state.AuthType == "oauth2"
			if opt.Value == "ollama" || (state.IsProviderConfigured(opt.Value) && !isOAuth) {
				st.GoToStep(StepMode)
			} else {
				st.GoToStep(StepCredentials)
			}
		},
		OnCancel: func() {
			if !st.GoBack() && props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

func renderCredentialsStep(st onboardingActions, props OnboardingWizardProps, state OnboardingState) kitex.Node {
	prov := state.SelectedProvider
	if prov == "" && len(state.Status.MissingCredentials) > 0 {
		prov = state.Status.MissingCredentials[0]
	}

	summary := state.ProviderSummary(prov)
	if state.AuthType == "oauth2" || (summary != nil && summary.AuthType == "oauth2") {
		return renderOAuthCredentialsStep(st, props, state)
	}

	options := []uicomponents.Option{
		{
			Value:       "verify",
			Label:       "Verify & continue",
			Description: "Verify credentials against the provider API",
		},
		{
			Value:       "skip",
			Label:       "Skip verification",
			Description: "Proceed without testing credentials now",
		},
	}

	return Picker(PickerProps{
		Title:    fmt.Sprintf("Configure %s credentials", ProviderDisplayName(prov, "")),
		Subtitle: "Enter the required API key or credentials.",
		Options:  options,
		InputActions: map[string]InputAction{
			"key": {
				Prompt: "API Key: ",
				OnSubmit: func(_ uicomponents.Option, val string) {
					st.SetOnboardingCredentials(val, state.Endpoint, state.AuthType, state.AuthEnv)
				},
			},
		},
		OnSelect: func(opt uicomponents.Option) {
			if opt.Value == "verify" && state.APIKey != "" {
				ctx := context.Background()

				resp, err := props.Client.VerifyProvider(ctx, api.VerifyProviderRequest{
					Provider: state.SelectedProvider,
					APIKey:   state.APIKey,
				})
				if err == nil && resp.Valid {
					st.GoToStep(StepMode)
					return
				}
			}
			st.GoToStep(StepMode)
		},
		OnCancel: func() {
			if !st.GoBack() && props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

type oauthWaiterProps struct {
	Draft        onboardingActions
	Client       *client.Client
	Provider     string
	OAuthAuthURL string
}

func oauthWaiter(props oauthWaiterProps) kitex.Node {
	return oauthWaiterFC.Props(props)
}

var oauthWaiterFC = kitex.FC("OAuthWaiter", func(props oauthWaiterProps) kitex.Node {
	st := props.Draft
	kitex.UseInterval(func() {
		resp, err := props.Client.GetProviderAuthStatus(context.Background(), props.Provider)
		if err == nil && resp != nil {
			switch resp.Status {
			case "authenticated":
				st.SetOnboardingOAuth("authenticated", "", resp.Account, "")
				st.GoToStep(StepMode)
			case "error":
				st.SetOnboardingOAuth("error", "", "", resp.Error)
			}
		}
	}, 500*time.Millisecond, st, props.Client, props.Provider)

	options := []uicomponents.Option{
		{
			Value:       "cancel",
			Label:       "Cancel authorization",
			Description: "Abort browser login and return to provider options",
		},
	}

	titleName := ProviderDisplayName(props.Provider, "")

	subtitle := fmt.Sprintf("Waiting for %s authorization in the browser…", titleName)
	if props.OAuthAuthURL != "" {
		subtitle = fmt.Sprintf("If the browser did not open, visit:\n%s", props.OAuthAuthURL)
	}

	return Picker(PickerProps{
		Title:    fmt.Sprintf("Authenticating with %s", titleName),
		Subtitle: subtitle,
		Options:  options,
		OnSelect: func(_ uicomponents.Option) {
			st.SetOnboardingOAuth("idle", "", "", "")
		},
		OnCancel: func() {
			st.SetOnboardingOAuth("idle", "", "", "")
		},
	})
})

func renderOAuthCredentialsStep(st onboardingActions, props OnboardingWizardProps, state OnboardingState) kitex.Node {
	prov := state.SelectedProvider
	if prov == "" && len(state.Status.MissingCredentials) > 0 {
		prov = state.Status.MissingCredentials[0]
	}

	titleName := ProviderDisplayName(prov, "")

	envVar := state.AuthEnv
	if envVar == "" {
		envVar = strings.ToUpper(prov) + "_TOKEN"
	}

	if state.OAuthStatus == "authorizing" {
		return oauthWaiter(oauthWaiterProps{
			Draft:        st,
			Client:       props.Client,
			Provider:     prov,
			OAuthAuthURL: state.OAuthAuthURL,
		})
	}

	summary := state.ProviderSummary(prov)
	browserOnly := summary != nil && summary.BrowserAuthLabel != ""
	startLogin := func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			resp, err := props.Client.StartProviderAuth(ctx, prov)
			if err != nil {
				st.SetOnboardingOAuth("error", "", "", err.Error())
				return
			}
			st.SetOnboardingOAuth("authorizing", resp.AuthURL, "", "")

			if resp.AuthURL != "" {
				_ = auth.OpenBrowser(resp.AuthURL)
			}
		}()
	}
	isAuthenticated := (summary != nil && summary.HasKey) || state.OAuthStatus == "authenticated"

	currentAccount := ""
	if summary != nil && summary.Account != "" {
		currentAccount = summary.Account
	} else if state.OAuthAccount != "" {
		currentAccount = state.OAuthAccount
	}

	if isAuthenticated {
		accountDesc := fmt.Sprintf("Authenticated via %s OAuth", titleName)
		if currentAccount != "" {
			accountDesc = fmt.Sprintf("Active Account: %s", currentAccount)
		}

		options := []uicomponents.Option{
			{
				Value:       "continue",
				Label:       "Continue with active account",
				Description: accountDesc,
			},
			{
				Value:       "reauth",
				Label:       "Switch account / Re-authenticate",
				Description: "Opens browser to log in with a different account",
			},
			{
				Value:       "env",
				Label:       fmt.Sprintf("Use %s", envVar),
				Description: "Provide an explicit static token",
			},
		}
		if browserOnly {
			options[1].Label = "Re-authenticate"
			options[1].Description = "Opens the browser to renew sign-in"
			options = options[:2]
		}

		return Picker(PickerProps{
			Title:    fmt.Sprintf("%s Credentials", titleName),
			Subtitle: fmt.Sprintf("✓ %s", accountDesc),
			Options:  options,
			InputActions: map[string]InputAction{
				"env": {
					Prompt: fmt.Sprintf("%s: ", envVar),
					OnSubmit: func(_ uicomponents.Option, val string) {
						st.SetOnboardingCredentials(val, state.Endpoint, "oauth2", envVar)
						st.GoToStep(StepMode)
					},
				},
			},
			OnSelect: func(opt uicomponents.Option) {
				switch opt.Value {
				case "continue":
					st.GoToStep(StepMode)
				case "reauth":
					startLogin()
				}
			},
			OnCancel: func() {
				if !st.GoBack() && props.OnExit != nil {
					props.OnExit()
				}
			},
		})
	}

	options := []uicomponents.Option{
		{
			Value:       "login",
			Label:       fmt.Sprintf("Log in with %s (Browser)", titleName),
			Description: fmt.Sprintf("Opens your browser to sign in with %s OAuth (PKCE)", titleName),
		},
	}
	if browserOnly {
		options[0].Label = summary.BrowserAuthLabel
		options[0].Description = "Opens the browser on the daemon host"
	} else {
		options = append(options, uicomponents.Option{
			Value:       "env",
			Label:       fmt.Sprintf("Use %s", envVar),
			Description: "Provide an explicit static environment token",
		})
	}
	options = append(options, uicomponents.Option{
		Value:       "skip",
		Label:       "Skip for now",
		Description: fmt.Sprintf("Configure %s credentials later", titleName),
	})

	subtitle := fmt.Sprintf("Authenticate with %s to access its models.", titleName)
	if state.OAuthError != "" {
		subtitle = fmt.Sprintf("Authentication error: %s. Try again:", state.OAuthError)
	}

	return Picker(PickerProps{
		Title:    fmt.Sprintf("Configure %s Credentials", titleName),
		Subtitle: subtitle,
		Options:  options,
		InputActions: map[string]InputAction{
			"env": {
				Prompt: fmt.Sprintf("%s: ", envVar),
				OnSubmit: func(_ uicomponents.Option, val string) {
					st.SetOnboardingCredentials(val, state.Endpoint, "oauth2", envVar)
					st.GoToStep(StepMode)
				},
			},
		},
		OnSelect: func(opt uicomponents.Option) {
			switch opt.Value {
			case "login":
				startLogin()
			case "skip":
				st.GoToStep(StepMode)
			}
		},
		OnCancel: func() {
			if !st.GoBack() && props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

func renderModeStep(st onboardingActions, props OnboardingWizardProps) kitex.Node {
	options := []uicomponents.Option{
		{
			Value:       string(api.ModeDefault),
			Label:       "Default",
			Description: "Read tools run; edits, shell and network ask (recommended)",
		},
		{
			Value:       string(api.ModeAcceptEdits),
			Label:       "Accept edits",
			Description: "File edits run; shell and network ask",
		},
		{
			Value:       string(api.ModePlan),
			Label:       "Plan",
			Description: "Investigate and draft plans without editing code; mutations ask",
		},
		{
			Value:       string(api.ModeAsk),
			Label:       "Ask",
			Description: "Answer questions without modifying code; mutations ask",
		},
		{
			Value:       string(api.ModeAuto),
			Label:       "Auto",
			Description: "Run everything except denied/excluded tools",
		},
	}

	return Picker(PickerProps{
		Title:    "Default permission mode",
		Subtitle: "Change any time with /mode or shift+tab (session only).",
		Options:  options,
		OnSelect: func(opt uicomponents.Option) {
			st.SetOnboardingMode(api.PermissionMode(opt.Value))
			st.GoToStep(StepTools)
		},
		OnCancel: func() {
			if !st.GoBack() && props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

func renderToolsStep(st onboardingActions, props OnboardingWizardProps, state OnboardingState) kitex.Node {
	availableTools := []struct {
		name  string
		group string
	}{
		{"view", "Read"},
		{"ls", "Read"},
		{"glob", "Read"},
		{"grep", "Read"},
		{"tool_search", "Read"},
		{"edit", "Write"},
		{"write", "Write"},
		{"remove", "Write"},
		{"bash", "Execute"},
		{"web_fetch", "Network"},
		{"web_search", "Network"},
		{"download", "Network"},
		{"invoke_agent", "Agents"},
		{"manage_agents", "Agents"},
		{"todos", "Agents"},
		{"tasks", "Agents"},
	}

	var options []uicomponents.Option

	for _, t := range availableTools {
		enabled := !state.DisabledTools[t.name]

		glyph := "[x] "
		if !enabled {
			glyph = "[ ] "
		}
		options = append(options, uicomponents.Option{
			Value:       t.name,
			Label:       glyph + t.name,
			Description: fmt.Sprintf("Group: %s", t.group),
		})
	}

	for _, m := range state.Status.GlobalMCPs {
		enabled := !state.DisabledMCPs[m]

		glyph := "[x] "
		if !enabled {
			glyph = "[ ] "
		}
		options = append(options, uicomponents.Option{
			Value:       "mcp:" + m,
			Label:       glyph + m,
			Description: "Group: MCP (Global server)",
		})
	}

	return Picker(PickerProps{
		Title:    "Which tools can agents use?",
		Subtitle: "space to toggle · enter to continue · esc to go back",
		Options:  options,
		Bindings: []uicomponents.KeyBinding{
			{Key: "space", Label: "toggle"},
			{Key: "enter", Label: "continue"},
			{Key: "esc", Label: "back"},
		},
		Keys: map[string]func(uicomponents.Option){
			"space": func(opt uicomponents.Option) {
				if after, ok := strings.CutPrefix(opt.Value, "mcp:"); ok {
					st.ToggleOnboardingMCP(after)
				} else {
					st.ToggleOnboardingTool(opt.Value)
				}
			},
		},
		OnSelect: func(opt uicomponents.Option) {
			st.GoToStep(StepReview)
		},
		OnCancel: func() {
			if !st.GoBack() && props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

func renderReviewStep(
	appStore *controller.Controller,
	st onboardingActions,
	props OnboardingWizardProps,
	state OnboardingState,
	sheet onboardingStyles,
) kitex.Node {
	var changes []string
	if state.Scope != "user" {
		changes = append(changes, "+ WORKSPACE.md (defaultProvider: "+state.SelectedProvider+")")

		changes = append(changes, "+ .agents/providers/"+state.SelectedProvider+".yaml")
		if state.APIKey != "" {
			changes = append(changes, "~ .env (git-ignored automatically)")
			changes = append(changes, "~ .gitignore (+ .env)")
		}
	} else {
		changes = append(changes, "• ~/.config/tasksmith/agents/providers/"+state.SelectedProvider+".yaml")
		if state.APIKey != "" {
			changes = append(changes, "• ~/.config/tasksmith/.env")
		}
	}

	changes = append(changes, "• ~/.config/tasksmith/permissions.json (defaultMode: "+string(state.DefaultMode)+")")
	if excluded := countToggledOff(
		state.DisabledTools,
	) + countToggledOff(
		state.DisabledMCPs,
	); excluded > 0 &&
		state.Scope != "user" {
		changes = append(changes, fmt.Sprintf("+ WORKSPACE.md policies (%d tool/MCP exclusions)", excluded))
	}
	changes = append(changes, "• trust.json, workspace.json")

	options := []uicomponents.Option{
		{
			Value:       "write",
			Label:       "Write files and start",
			Description: "Apply configurations and begin session",
		},
		{
			Value:       "back",
			Label:       "Back",
			Description: "Return to previous screen to edit settings",
		},
	}

	summaryNode := kitex.Box.Style(sheet.summary, kitex.Map(changes, func(change string, _ int) kitex.Node {
		return kitex.Span.Style(sheet.primary, kitex.Textf("  %s", change))
	}))

	return Picker(PickerProps{
		Title:    "Ready to write",
		Subtitle: "Review configuration before writing to disk.",
		Header:   summaryNode,
		Options:  options,
		OnSelect: func(opt uicomponents.Option) {
			if opt.Value == "write" {
				ctx := context.Background()
				if skipped, err := CompleteOnboarding(ctx, props.Client, st.Store); err == nil {
					appStore.AppendSkippedPresetAliasNotices(skipped)

					if props.OnFinish != nil {
						props.OnFinish(st.Get().OfferInit)
					}
				}
			} else {
				_ = st.GoBack()
			}
		},
		OnCancel: func() {
			if !st.GoBack() && props.OnExit != nil {
				props.OnExit()
			}
		},
	})
}

// countToggledOff reports how many entries in an onboarding toggle map were
// switched off, so the review step can state how many exclusions will be
// written into WORKSPACE.md policies.
func countToggledOff(m map[string]bool) int {
	n := 0

	for _, disabled := range m {
		if disabled {
			n++
		}
	}

	return n
}

func toTrustStatus(s api.WorkspaceStatus) api.TrustStatus {
	return api.TrustStatus{
		Path:               s.Path,
		IsTrusted:          s.IsTrusted,
		FingerprintChanged: s.FingerprintChanged,
		Executables:        s.Executables,
	}
}

type onboardingStyles struct {
	error, root, titleBar, column, title, muted, accent, primary, header, row, summary style.Style
}

func newOnboardingStyles(s *theme.Scheme) onboardingStyles {
	c := styles.NewCommon(s)

	return onboardingStyles{
		error: c.Error,
		root:  c.Column.Width(style.Percent(100)),
		titleBar: c.Row.
			Display(style.DisplayFlex).
			MarginBottom(1),
		column:  c.Column.Display(style.DisplayFlex),
		title:   c.Title,
		muted:   c.Muted,
		accent:  c.Accent,
		primary: c.Primary,
		header: c.Column.
			Border(style.RoundedBorder().Color(s.Color.Border.Default)).
			Padding(1).
			MarginBottom(1),
		row:     c.Row,
		summary: c.Column.MarginBottom(1),
	}
}
