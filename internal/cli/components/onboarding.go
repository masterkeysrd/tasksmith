package components

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/loom/auth"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type OnboardingWizardStyles struct {
	Error, Root, TitleBar, Column, Title, Muted, Accent, Primary, Header, Row, Summary style.Style
}

func NewOnboardingWizardStyles(s *theme.Scheme) OnboardingWizardStyles {
	c := styles.NewCommon(s)

	return OnboardingWizardStyles{
		Error: c.Error,
		Root:  c.Column.Width(style.Pct(100)),
		TitleBar: c.Row.
			Display(style.DisplayFlex).
			MarginBottom(1),
		Column:  c.Column.Display(style.DisplayFlex),
		Title:   c.Title,
		Muted:   c.Muted,
		Accent:  c.Accent,
		Primary: c.Primary,
		Header: c.Column.
			Border(style.RoundedBorder().Color(s.Color.Border.Default)).
			Padding(1).
			MarginBottom(1),
		Row: c.Row,
		Summary: c.Column.
			Display(style.DisplayFlex).
			MarginBottom(1),
	}
}

// OnboardingWizardProps configures the interactive onboarding wizard.
type OnboardingWizardProps struct {
	Client   *client.Client
	Request  uistate.OnboardingRequest
	OnFinish func(offerInit bool)
	OnExit   func()
}

// OnboardingWizard renders the multi-step onboarding/setup wizard matching §4.
var OnboardingWizard = kx.FC("OnboardingWizard", func(props OnboardingWizardProps) kx.Node {
	sheet := styles.Use(NewOnboardingWizardStyles)
	appStore := controller.Use()
	obStore := kx.UseMemo(func() *kites.Store[OnboardingState] {
		return newOnboardingStore(props.Request)
	}, props.Request.ID, props.Request.Workspace, props.Request.IsSetupCmd)
	st := onboardingActions{obStore}
	state := kites.Use(obStore, func(s OnboardingState) OnboardingState { return s })
	step := state.Step
	active := state.Active
	trustError, setTrustError := kx.UseState("")

	if !active {
		return nil
	}

	frame := WizardHeader.Props(WizardHeaderProps{
		Workspace: state.Workspace,
		Step:      step,
	})

	var content kx.Node

	switch step {
	case StepTrust:
		content = TrustStep.Props(TrustStepProps{
			AppStore: appStore,
			Draft:    st,
			Wizard:   props,
			State:    state,
			SetError: setTrustError,
		})
		if trustError() != "" {
			content = kx.Fragment(term.Span.Style(
				sheet.Error, kx.Text(trustError())), content)
		}
	case StepProviderSrc:
		content = ProviderSourceStep.Props(ProviderSourceStepProps{
			Draft:  st,
			Wizard: props,
			State:  state,
		})
	case StepProviderPick:
		content = ProviderPickStep.Props(ProviderPickStepProps{
			Draft:  st,
			Wizard: props,
			State:  state,
		})
	case StepCredentials:
		content = CredentialsStep.Props(CredentialsStepProps{
			Draft:  st,
			Wizard: props,
			State:  state,
		})
	case StepMode:
		content = ModeStep.Props(ModeStepProps{
			Draft:  st,
			Wizard: props,
			State:  state,
		})
	case StepTools:
		content = ToolsStep.Props(ToolsStepProps{
			Draft:  st,
			Wizard: props,
			State:  state,
		})
	case StepAttribution:
		content = AttributionStep.Props(AttributionStepProps{
			Draft:  st,
			Wizard: props,
			State:  state,
		})
	case StepReview:
		content = ReviewStep.Props(ReviewStepProps{
			AppStore: appStore,
			Draft:    st,
			Wizard:   props,
			State:    state,
		})
	default:
		content = nil
	}

	return term.Box.Style(
		sheet.Root,
		frame,
		content,
	)
})

type WizardHeaderProps struct {
	Workspace string
	Step      OnboardingStep
}

var WizardHeader = kx.FC("WizardHeader", func(props WizardHeaderProps) kx.Node {
	sheet := styles.Use(NewOnboardingWizardStyles)
	shortPath := format.ShortenHomePath(props.Workspace)

	stepIndex := 0

	switch props.Step {
	case StepTrust:
		stepIndex = 0
	case StepProviderSrc, StepProviderPick, StepCredentials:
		stepIndex = 1
	case StepMode:
		stepIndex = 2
	case StepTools:
		stepIndex = 3
	case StepAttribution:
		stepIndex = 4
	case StepReview:
		stepIndex = 5
	}

	labels := []string{"Trust", "Provider", "Mode", "Tools", "Attribution", "Review"}
	breadcrumbs := kx.Map(labels, func(label string, i int) kx.Node {
		dot := "○ "
		if i <= stepIndex {
			dot = "● "
		}

		return kx.Fragment(
			kx.If(i > 0, func() kx.Node { return term.Span.Style(sheet.Muted, kx.Text(" ─ ")) }),
			term.Span.Style(sheet.Muted.When(i <= stepIndex, sheet.Accent), kx.Text(dot)),
			term.Span.Style(sheet.Primary, kx.Text(label)),
		)
	})
	titleBar := term.Box.Style(
		sheet.TitleBar,
		AnimatedMascot.Props(AnimatedMascotProps{IdleWait: mascotIdleWait}),
		term.Box.Style(
			sheet.Column,
			term.Box(term.BoxProps{}, term.Span.Style(
				sheet.Title, kx.Text("TaskSmith setup"))),
			term.Box(term.BoxProps{}, term.Span.Style(
				sheet.Muted, kx.Text(shortPath))),
		),
	)

	return term.Box.Style(
		sheet.Header,
		titleBar,
		term.Box.Style(
			sheet.Row, breadcrumbs),
	)
})

type TrustStepProps struct {
	AppStore *controller.Controller
	Draft    onboardingActions
	Wizard   OnboardingWizardProps
	State    OnboardingState
	SetError func(string)
}

var TrustStep = kx.FC("TrustStep", func(props TrustStepProps) kx.Node {
	trusting, setTrusting := kx.UseState(false)

	return TrustPrompt.Props(TrustPromptProps{
		Status: toTrustStatus(props.State.Status),
		Busy:   trusting(),
		OnSelect: func(decision TrustDecision) {
			switch decision {
			case TrustDecisionFolder, TrustDecisionParent:
				scope := api.TrustScopeFolder
				if decision == TrustDecisionParent {
					scope = api.TrustScopeParent
				}

				if trusting() {
					return
				}
				setTrusting(true)
				props.SetError("")

				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()

					if err := props.AppStore.TrustWorkspace(
						ctx,
						props.Wizard.Client,
						scope,
						props.State.Status,
					); err != nil {
						setTrusting(false)
						props.SetError("Could not trust workspace: " + err.Error())

						return
					}

					setTrusting(false)
					nextStepAfterTrust(
						props.Draft,
						props.State,
						props.AppStore.App.Action((*uistate.AppState).CloseOnboarding),
					)
				}()
			case TrustDecisionRestricted:
				// Proceed into restricted mode session
				if props.Wizard.OnFinish != nil {
					props.Wizard.OnFinish(false)
				}
			case TrustDecisionExit:
				if props.Wizard.OnExit != nil {
					props.Wizard.OnExit()
				}
			}
		},
		OnCancel: func() {
			if props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type ProviderSourceStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var ProviderSourceStep = kx.FC("ProviderSourceStep", func(props ProviderSourceStepProps) kx.Node {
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

	return Picker.Props(PickerProps{
		Title:    "How should this workspace connect to models?",
		Subtitle: "Choose how to configure model providers for this directory.",
		Options:  options,
		Bindings: onboardingStepBindings(props.State, "select"),
		Keys:     onboardingBackKeys(props.Draft, props.State, nil),
		OnSelect: func(opt uicomponents.Option) {
			switch opt.Value {
			case "global":
				props.Draft.SetOnboardingScope("user")
				props.Draft.GoToStep(StepMode)
			case "project":
				props.Draft.SetOnboardingScope("project")
				props.Draft.GoToStep(StepProviderPick)
			default:
				props.Draft.SetOnboardingScope("workspace")
				props.Draft.GoToStep(StepProviderPick)
			}
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type ProviderPickStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var ProviderPickStep = kx.FC("ProviderPickStep", func(props ProviderPickStepProps) kx.Node {
	presetList := []struct {
		name string
		desc string
	}{
		{"anthropic", "claude-sonnet-5-5, opus-5-5, haiku-5-5"},
		{"openai", "gpt-6.2-sol, gpt-6.3-astra"},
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
		if summary := props.State.ProviderSummary(p.name); summary != nil && summary.HasKey {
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

	scopeHint := fmt.Sprintf("Scope: [%s]  (tab to change)", props.State.Scope)

	return Picker.Props(PickerProps{
		Title:    "Choose a provider",
		Subtitle: scopeHint,
		Options:  options,
		Bindings: onboardingStepBindings(
			props.State,
			"select",
			uicomponents.KeyBinding{Key: "tab", Label: "cycle scope"},
		),
		Keys: onboardingBackKeys(props.Draft, props.State, map[string]func(uicomponents.Option){
			"tab": func(_ uicomponents.Option) {
				switch props.State.Scope {
				case "user":
					props.Draft.SetOnboardingScope("workspace")
				case "workspace":
					props.Draft.SetOnboardingScope("project")
				default:
					props.Draft.SetOnboardingScope("user")
				}
			},
		}),
		OnSelect: func(opt uicomponents.Option) {
			props.Draft.SetOnboardingProvider(opt.Value)
			summary := props.State.ProviderSummary(opt.Value)

			isOAuth := (summary != nil && summary.AuthType == "oauth2") || props.State.AuthType == "oauth2"
			if opt.Value == "ollama" || (props.State.IsProviderConfigured(opt.Value) && !isOAuth) {
				props.Draft.GoToStep(StepMode)
			} else {
				props.Draft.GoToStep(StepCredentials)
			}
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type CredentialsStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var CredentialsStep = kx.FC("CredentialsStep", func(props CredentialsStepProps) kx.Node {
	prov := props.State.SelectedProvider
	if prov == "" && len(props.State.Status.MissingCredentials) > 0 {
		prov = props.State.Status.MissingCredentials[0]
	}

	summary := props.State.ProviderSummary(prov)
	if props.State.AuthType == "oauth2" || (summary != nil && summary.AuthType == "oauth2") {
		return OAuthCredentialsStep.Props(OAuthCredentialsStepProps(props))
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

	return Picker.Props(PickerProps{
		Title:    fmt.Sprintf("Configure %s credentials", ProviderDisplayName(prov, "")),
		Subtitle: "Enter the required API key or credentials.",
		Options:  options,
		Bindings: onboardingStepBindings(props.State, "select"),
		Keys:     onboardingBackKeys(props.Draft, props.State, nil),
		InputActions: map[string]InputAction{
			"key": {
				Prompt: "API Key: ",
				OnSubmit: func(_ uicomponents.Option, val string) {
					props.Draft.SetOnboardingCredentials(
						val,
						props.State.Endpoint,
						props.State.AuthType,
						props.State.AuthEnv,
					)
				},
			},
		},
		OnSelect: func(opt uicomponents.Option) {
			if opt.Value == "verify" && props.State.APIKey != "" {
				ctx := context.Background()

				resp, err := props.Wizard.Client.VerifyProvider(ctx, api.VerifyProviderRequest{
					Provider: props.State.SelectedProvider,
					APIKey:   props.State.APIKey,
				})
				if err == nil && resp.Valid {
					props.Draft.GoToStep(StepMode)
					return
				}
			}
			props.Draft.GoToStep(StepMode)
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type OAuthCredentialsStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var OAuthCredentialsStep = kx.FC("OAuthCredentialsStep", func(props OAuthCredentialsStepProps) kx.Node {
	prov := props.State.SelectedProvider
	if prov == "" && len(props.State.Status.MissingCredentials) > 0 {
		prov = props.State.Status.MissingCredentials[0]
	}

	titleName := ProviderDisplayName(prov, "")

	envVar := props.State.AuthEnv
	if envVar == "" {
		envVar = strings.ToUpper(prov) + "_TOKEN"
	}

	if props.State.OAuthStatus == "authorizing" {
		return OAuthWaiter.Props(OAuthWaiterProps{
			Draft:        props.Draft,
			Client:       props.Wizard.Client,
			Provider:     prov,
			OAuthAuthURL: props.State.OAuthAuthURL,
		})
	}

	summary := props.State.ProviderSummary(prov)
	browserOnly := summary != nil && summary.BrowserAuthLabel != ""
	startLogin := func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			resp, err := props.Wizard.Client.StartProviderAuth(ctx, prov)
			if err != nil {
				props.Draft.SetOnboardingOAuth("error", "", "", err.Error())
				return
			}
			props.Draft.SetOnboardingOAuth("authorizing", resp.AuthURL, "", "")

			if resp.AuthURL != "" {
				_ = auth.OpenBrowser(resp.AuthURL)
			}
		}()
	}
	isAuthenticated := (summary != nil && summary.HasKey) || props.State.OAuthStatus == "authenticated"

	currentAccount := ""
	if summary != nil && summary.Account != "" {
		currentAccount = summary.Account
	} else if props.State.OAuthAccount != "" {
		currentAccount = props.State.OAuthAccount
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

		return Picker.Props(PickerProps{
			Title:    fmt.Sprintf("%s Credentials", titleName),
			Subtitle: fmt.Sprintf("✓ %s", accountDesc),
			Options:  options,
			Bindings: onboardingStepBindings(props.State, "select"),
			Keys:     onboardingBackKeys(props.Draft, props.State, nil),
			InputActions: map[string]InputAction{
				"env": {
					Prompt: fmt.Sprintf("%s: ", envVar),
					OnSubmit: func(_ uicomponents.Option, val string) {
						props.Draft.SetOnboardingCredentials(val, props.State.Endpoint, "oauth2", envVar)
						props.Draft.GoToStep(StepMode)
					},
				},
			},
			OnSelect: func(opt uicomponents.Option) {
				switch opt.Value {
				case "continue":
					props.Draft.GoToStep(StepMode)
				case "reauth":
					startLogin()
				}
			},
			OnCancel: func() {
				if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
					props.Wizard.OnExit()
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
	if props.State.OAuthError != "" {
		subtitle = fmt.Sprintf("Authentication error: %s. Try again:", props.State.OAuthError)
	}

	return Picker.Props(PickerProps{
		Title:    fmt.Sprintf("Configure %s Credentials", titleName),
		Subtitle: subtitle,
		Options:  options,
		Bindings: onboardingStepBindings(props.State, "select"),
		Keys:     onboardingBackKeys(props.Draft, props.State, nil),
		InputActions: map[string]InputAction{
			"env": {
				Prompt: fmt.Sprintf("%s: ", envVar),
				OnSubmit: func(_ uicomponents.Option, val string) {
					props.Draft.SetOnboardingCredentials(val, props.State.Endpoint, "oauth2", envVar)
					props.Draft.GoToStep(StepMode)
				},
			},
		},
		OnSelect: func(opt uicomponents.Option) {
			switch opt.Value {
			case "login":
				startLogin()
			case "skip":
				props.Draft.GoToStep(StepMode)
			}
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type OAuthWaiterProps struct {
	Draft        onboardingActions
	Client       *client.Client
	Provider     string
	OAuthAuthURL string
}

var OAuthWaiter = kx.FC("OAuthWaiter", func(props OAuthWaiterProps) kx.Node {
	st := props.Draft
	kx.UseInterval(func() {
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

	return Picker.Props(PickerProps{
		Title:    fmt.Sprintf("Authenticating with %s", titleName),
		Subtitle: subtitle,
		Options:  options,
		Bindings: []uicomponents.KeyBinding{
			{Key: "enter", Label: "cancel"},
			{Key: "esc", Label: "back"},
		},
		OnSelect: func(_ uicomponents.Option) {
			st.SetOnboardingOAuth("idle", "", "", "")
		},
		OnCancel: func() {
			st.SetOnboardingOAuth("idle", "", "", "")
		},
	})
})

type ModeStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var ModeStep = kx.FC("ModeStep", func(props ModeStepProps) kx.Node {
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

	return Picker.Props(PickerProps{
		Title:    "Default permission mode",
		Subtitle: "Change any time with /mode or shift+tab (session only).",
		Options:  options,
		Bindings: onboardingStepBindings(props.State, "select"),
		Keys:     onboardingBackKeys(props.Draft, props.State, nil),
		OnSelect: func(opt uicomponents.Option) {
			props.Draft.SetOnboardingMode(api.PermissionMode(opt.Value))
			props.Draft.GoToStep(StepTools)
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type ToolsStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var ToolsStep = kx.FC("ToolsStep", func(props ToolsStepProps) kx.Node {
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
		enabled := !props.State.DisabledTools[t.name]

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

	for _, m := range props.State.Status.GlobalMCPs {
		enabled := !props.State.DisabledMCPs[m]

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

	return Picker.Props(PickerProps{
		Title:    "Which tools can agents use?",
		Subtitle: "space to toggle · enter to continue · esc to go back",
		Options:  options,
		Bindings: onboardingStepBindings(
			props.State,
			"continue",
			uicomponents.KeyBinding{Key: "space", Label: "toggle"},
		),
		Keys: onboardingBackKeys(props.Draft, props.State, map[string]func(uicomponents.Option){
			"space": func(opt uicomponents.Option) {
				if after, ok := strings.CutPrefix(opt.Value, "mcp:"); ok {
					props.Draft.ToggleOnboardingMCP(after)
				} else {
					props.Draft.ToggleOnboardingTool(opt.Value)
				}
			},
		}),
		OnSelect: func(opt uicomponents.Option) {
			props.Draft.GoToStep(StepAttribution)
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type AttributionStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var AttributionStep = kx.FC("AttributionStep", func(props AttributionStepProps) kx.Node {
	sheet := styles.Use(NewOnboardingWizardStyles)

	commitPreview, prPreview := attributionPreviewStrings(props.State.Status.Attribution)
	hasExisting := props.State.Status.Attribution != nil
	existingEnabled := hasExisting && props.State.Status.Attribution.IsEnabled()

	enableOpt := uicomponents.Option{
		Value:       "enable",
		Label:       "Yes, include attribution",
		Description: "Append the trailer and PR footer above",
	}
	disableOpt := uicomponents.Option{
		Value:       "disable",
		Label:       "No, disable attribution",
		Description: "Keep commits and PRs unattributed",
	}

	var options []uicomponents.Option

	switch {
	case !hasExisting:
		enableOpt.Label = "Yes, include attribution (default)"
		options = []uicomponents.Option{enableOpt, disableOpt}
	case existingEnabled:
		enableOpt.Label = "Yes, include attribution (current)"
		options = []uicomponents.Option{enableOpt, disableOpt}
	default:
		disableOpt.Label = "No, disable attribution (current)"
		options = []uicomponents.Option{disableOpt, enableOpt}
	}

	headerNode := term.Box.Style(
		sheet.Summary,
		term.Box.Style(sheet.Row, term.Span.Style(sheet.Muted, kx.Text("Preview when enabled:"))),
		uicomponents.KVList.Props(uicomponents.KVListProps{
			Indent: 2,
			Items: []uicomponents.KVItem{
				{
					Label:     "Commit",
					Value:     commitPreview,
					OmitEmpty: true,
				},
				{
					Label:     "PR",
					Value:     prPreview,
					OmitEmpty: true,
				},
			},
		}),
	)

	return Picker.Props(PickerProps{
		Title:    "Git commit & PR attribution",
		Subtitle: "Saved to ~/.config/tasksmith/settings.json — disable now or edit anytime.",
		Header:   headerNode,
		Options:  options,
		Bindings: onboardingStepBindings(props.State, "select"),
		Keys:     onboardingBackKeys(props.Draft, props.State, nil),
		OnSelect: func(opt uicomponents.Option) {
			props.Draft.SetOnboardingAttribution(opt.Value == "enable")
			props.Draft.GoToStep(StepReview)
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

type ReviewStepProps struct {
	AppStore *controller.Controller
	Draft    onboardingActions
	Wizard   OnboardingWizardProps
	State    OnboardingState
}

var ReviewStep = kx.FC("ReviewStep", func(props ReviewStepProps) kx.Node {
	sheet := styles.Use(NewOnboardingWizardStyles)
	writing, setWriting := kx.UseState(false)
	writeError, setWriteError := kx.UseState("")

	var changes []string
	if props.State.Scope != "user" {
		changes = append(changes, "+ WORKSPACE.md (defaultProvider: "+props.State.SelectedProvider+")")

		changes = append(changes, "+ .agents/providers/"+props.State.SelectedProvider+".yaml")
		if props.State.APIKey != "" {
			changes = append(changes, "~ .env (git-ignored automatically)")
			changes = append(changes, "~ .gitignore (+ .env)")
		}
	} else {
		changes = append(changes, "• ~/.config/tasksmith/agents/providers/"+props.State.SelectedProvider+".yaml")
		if props.State.APIKey != "" {
			changes = append(changes, "• ~/.config/tasksmith/.env")
		}
	}

	changes = append(
		changes,
		"• ~/.config/tasksmith/permissions.json (defaultMode: "+string(props.State.DefaultMode)+")",
	)

	attrSummary := "disabled"
	if props.State.AttributionEnabled {
		attrSummary = "enabled"
	}

	changes = append(
		changes,
		"• ~/.config/tasksmith/settings.json (attribution: "+attrSummary+")",
	)
	if excluded := countToggledOff(
		props.State.DisabledTools,
	) + countToggledOff(
		props.State.DisabledMCPs,
	); excluded > 0 &&
		props.State.Scope != "user" {
		changes = append(changes, fmt.Sprintf("+ WORKSPACE.md policies (%d tool/MCP exclusions)", excluded))
	}
	changes = append(changes, "• trust.json, workspace.json")

	writeLabel := "Write files and start"
	writeDescription := "Apply configurations and begin session"

	if writing() {
		writeLabel = "Writing configuration…"
		writeDescription = "Please wait while files are written"
	}

	options := []uicomponents.Option{
		{
			Value:       "write",
			Label:       writeLabel,
			Description: writeDescription,
		},
		{
			Value:       "back",
			Label:       "Back",
			Description: "Return to previous screen to edit settings",
		},
	}

	summaryNode := term.Box.Style(sheet.Summary, kx.Map(changes, func(change string, _ int) kx.Node {
		return term.Box.Style(sheet.Row, term.Span.Style(sheet.Primary, kx.Textf("  %s", change)))
	}))
	headerNode := kx.Fragment(
		summaryNode,
		kx.If(writeError() != "", func() kx.Node {
			return term.Span.Style(sheet.Error, kx.Text(writeError()))
		}),
	)

	return Picker.Props(PickerProps{
		Title: "Ready to write",
		Subtitle: func() string {
			if writing() {
				return "Loading… Writing configuration to disk."
			}

			return "Review configuration before writing to disk."
		}(),
		Header:   headerNode,
		Options:  options,
		Bindings: onboardingStepBindings(props.State, "confirm"),
		Keys:     onboardingBackKeys(props.Draft, props.State, nil),
		OnSelect: func(opt uicomponents.Option) {
			if opt.Value == "write" {
				if writing() {
					return
				}
				setWriting(true)
				setWriteError("")

				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()

					skipped, err := CompleteOnboarding(ctx, props.Wizard.Client, props.Draft.Store)
					if err != nil {
						setWriting(false)
						setWriteError("Could not write configuration: " + err.Error())

						return
					}

					setWriting(false)
					props.AppStore.AppendSkippedPresetAliasNotices(skipped)

					if props.Wizard.OnFinish != nil {
						props.Wizard.OnFinish(props.Draft.Get().OfferInit)
					}
				}()
			} else {
				_ = props.Draft.GoBack()
			}
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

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

func attributionPreviewStrings(existing *api.AttributionSettings) (string, string) {
	if existing != nil && existing.IsEnabled() {
		var commit, pr string

		if existing.Commit != nil {
			commit = strings.TrimSpace(*existing.Commit)
		}

		if existing.PR != nil {
			pr = strings.TrimSpace(*existing.PR)
		}

		return commit, pr
	}

	return api.DefaultCommitAttribution, api.DefaultPRAttribution
}

func onboardingStepBindings(
	state OnboardingState,
	enterLabel string,
	extra ...uicomponents.KeyBinding,
) []uicomponents.KeyBinding {
	bindings := make([]uicomponents.KeyBinding, 0, len(extra)+3)
	bindings = append(bindings, uicomponents.KeyBinding{Key: "↑/↓", Label: "navigate"})
	bindings = append(bindings, extra...)
	bindings = append(bindings, uicomponents.KeyBinding{Key: "enter", Label: enterLabel})
	bindings = append(bindings, onboardingCancelBinding(state))

	return bindings
}

func onboardingCancelBinding(state OnboardingState) uicomponents.KeyBinding {
	if len(state.History) > 0 {
		return uicomponents.KeyBinding{Key: "esc", Label: "back"}
	}

	if state.IsSetupCmd {
		return uicomponents.KeyBinding{Key: "esc", Label: "cancel"}
	}

	return uicomponents.KeyBinding{Key: "esc", Label: "exit"}
}

func onboardingBackKeys(
	draft onboardingActions,
	state OnboardingState,
	extra map[string]func(uicomponents.Option),
) map[string]func(uicomponents.Option) {
	if len(state.History) == 0 {
		return extra
	}

	keys := make(map[string]func(uicomponents.Option), len(extra)+1)
	maps.Copy(keys, extra)
	keys["backspace"] = func(_ uicomponents.Option) {
		_ = draft.GoBack()
	}

	return keys
}
