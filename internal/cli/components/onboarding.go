package components

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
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
	Error, Root, Column, Title, Muted, PreMuted, Secondary, Accent, Primary, Success, Warning style.Style
	Header, Row, Summary, ScopeStrip, ActiveStep, FileSection                                 style.Style
}

func NewOnboardingWizardStyles(s *theme.Scheme) OnboardingWizardStyles {
	c := styles.NewCommon(s)
	pre := style.WhiteSpacePre

	return OnboardingWizardStyles{
		Error:     c.Error,
		Root:      c.Column.Width(style.Pct(100)),
		Column:    c.Column.Display(style.DisplayFlex),
		Title:     c.Title,
		Muted:     c.Muted,
		PreMuted:  c.Muted.WhiteSpace(pre),
		Secondary: c.Secondary,
		Accent:    c.Accent,
		Primary:   c.Primary,
		Success:   c.Success,
		Warning:   c.Warning,
		Header: c.Row.
			Display(style.DisplayFlex).
			MarginTop(1).
			MarginBottom(1),
		Row: c.Row.Display(style.DisplayFlex),
		Summary: c.Column.
			Display(style.DisplayFlex).
			MarginBottom(1),
		ScopeStrip: c.Row.
			Display(style.DisplayFlex).
			MarginTop(1).
			MarginBottom(1),
		ActiveStep: c.Primary.Bold(true),
		FileSection: c.Column.
			Display(style.DisplayFlex).
			MarginTop(1),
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
		Scope:     state.Scope,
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
	Scope     string
}

type wizardBreadcrumb struct {
	step  OnboardingStep
	label string
}

func wizardBreadcrumbs(scope string) []wizardBreadcrumb {
	if scope == "user" {
		return []wizardBreadcrumb{
			{StepTrust, "Trust"},
			{StepProviderPick, "Provider"},
			{StepMode, "Mode"},
			{StepAttribution, "Attribution"},
			{StepReview, "Review"},
		}
	}

	return []wizardBreadcrumb{
		{StepTrust, "Trust"},
		{StepProviderPick, "Provider"},
		{StepMode, "Mode"},
		{StepTools, "Tools"},
		{StepAttribution, "Attribution"},
		{StepReview, "Review"},
	}
}

func wizardBreadcrumbIndex(step OnboardingStep, crumbs []wizardBreadcrumb) int {
	canonical := step
	switch step {
	case StepProviderSrc, StepProviderPick, StepCredentials:
		canonical = StepProviderPick
	}

	for i, c := range crumbs {
		if c.step == canonical {
			return i
		}
	}

	return 0
}

var WizardHeader = kx.FC("WizardHeader", func(props WizardHeaderProps) kx.Node {
	sheet := styles.Use(NewOnboardingWizardStyles)
	shortPath := format.ShortenHomePath(props.Workspace)

	crumbs := wizardBreadcrumbs(props.Scope)
	stepIndex := wizardBreadcrumbIndex(props.Step, crumbs)

	breadcrumbs := kx.Map(crumbs, func(c wizardBreadcrumb, i int) kx.Node {
		var dot string
		var dotStyle, labelStyle style.Style

		switch {
		case i < stepIndex:
			dot = "✓ "
			dotStyle = sheet.Success
			labelStyle = sheet.Secondary
		case i == stepIndex:
			dot = "● "
			dotStyle = sheet.Accent
			labelStyle = sheet.ActiveStep
		default:
			dot = "○ "
			dotStyle = sheet.Muted
			labelStyle = sheet.Muted
		}

		return kx.Fragment(
			kx.If(i > 0, func() kx.Node { return term.Span.Style(sheet.PreMuted, kx.Text(" ─ ")) }),
			term.Span.Style(dotStyle.WhiteSpace(style.WhiteSpacePre), kx.Text(dot)),
			term.Span.Style(labelStyle, kx.Text(c.label)),
		)
	})

	return term.Box.Style(
		sheet.Header,
		AnimatedMascot.Props(AnimatedMascotProps{IdleWait: mascotIdleWait}),
		term.Box.Style(
			sheet.Column,
			term.Box(term.BoxProps{}, term.Span.Style(sheet.Title, kx.Text("TaskSmith setup"))),
			term.Box(term.BoxProps{}, term.Span.Style(sheet.Muted, kx.Text(shortPath))),
			term.Box.Style(sheet.Row, breadcrumbs),
		),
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
			Value:       "add_global",
			Label:       "Add a new global provider",
			Description: "Writes ~/.config/tasksmith/agents/providers/ (available in all workspaces)",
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
			case "add_global":
				props.Draft.SetOnboardingScope("user")
				props.Draft.GoToStep(StepProviderPick)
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
	sheet := styles.Use(NewOnboardingWizardStyles)
	presets := onboardingPresetSummaries(props.State.Status.GlobalProviders)
	options := make([]uicomponents.Option, 0, len(presets)+1)

	for _, p := range presets {
		desc := onboardingPresetDescription(p)
		if status := onboardingPresetStatus(p); status != "" {
			desc = fmt.Sprintf("%s    [%s]", desc, status)
		}

		options = append(options, uicomponents.Option{
			Value:       p.Name,
			Label:       ProviderDisplayName(p.Name, p.DisplayName),
			Description: desc,
			Search:      strings.TrimSpace(p.Name + " " + p.DisplayName + " " + p.AuthEnv),
		})
	}

	options = append(options, uicomponents.Option{
		Value:       "custom",
		Label:       "Custom provider…",
		Description: "OpenAI-compatible, Anthropic, Gemini, Ollama, or TypeSafe",
		Search:      "custom endpoint openai anthropic gemini ollama",
	})

	activeScope := cmp.Or(props.State.Scope, "user")
	scopes := []struct {
		id    string
		label string
	}{
		{"user", "User"},
		{"workspace", "Workspace"},
		{"project", "Project"},
	}

	scopeStrip := term.Box.Style(
		sheet.ScopeStrip,
		term.Span.Style(sheet.PreMuted, kx.Text("Scope: ")),
		kx.Map(scopes, func(sc struct{ id, label string }, i int) kx.Node {
			text := sc.label
			sty := sheet.PreMuted

			if sc.id == activeScope {
				text = "[" + sc.label + "]"
				sty = sheet.Accent.Bold(true).WhiteSpace(style.WhiteSpacePre)
			}

			return kx.Fragment(
				kx.If(i > 0, func() kx.Node { return term.Span.Style(sheet.PreMuted, kx.Text(" · ")) }),
				term.Span.Style(sty, kx.Text(text)),
			)
		}),
		term.Span.Style(sheet.PreMuted, kx.Text("   (tab to switch)")),
	)

	return Picker.Props(PickerProps{
		Title:          "Choose a provider",
		Header:         scopeStrip,
		Options:        options,
		Filterable:     true,
		FilterSafeKeys: true,
		Bindings: onboardingStepBindings(
			props.State,
			"select",
			uicomponents.KeyBinding{Key: "tab", Label: "cycle scope"},
		),
		Keys: map[string]func(uicomponents.Option){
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
		},
		OnSelect: func(opt uicomponents.Option) {
			props.Draft.SetOnboardingProvider(opt.Value)

			if opt.Value == "custom" || opt.Value == "ollama" {
				props.Draft.GoToStep(StepCredentials)
				return
			}

			summary := props.State.ProviderSummary(opt.Value)
			isOAuth := summary != nil && (summary.AuthType == "oauth2" || summary.BrowserAuthLabel != "")

			if props.State.IsProviderConfigured(opt.Value) && !isOAuth {
				props.Draft.GoToStep(StepMode)
				return
			}

			props.Draft.GoToStep(StepCredentials)
		},
		OnCancel: func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		},
	})
})

func onboardingPresetSummaries(global []api.ProviderSummary) []api.ProviderSummary {
	if len(global) > 0 {
		return global
	}

	return []api.ProviderSummary{
		{Name: "anthropic", AuthType: "bearer", AuthEnv: "ANTHROPIC_API_KEY"},
		{Name: "openai", AuthType: "bearer", AuthEnv: "OPENAI_API_KEY"},
		{Name: "codex", AuthType: "oauth2", BrowserAuthLabel: "Continue with ChatGPT"},
		{Name: "claudecode", AuthType: "oauth2", BrowserAuthLabel: "Continue with Claude"},
		{Name: "github-copilot", AuthType: "oauth2", BrowserAuthLabel: "Continue with GitHub"},
		{Name: "google-genai", AuthType: "bearer", AuthEnv: "GOOGLE_API_KEY"},
		{Name: "antigravity", AuthType: "oauth2"},
		{Name: "ollama", AuthType: "none"},
		{Name: "typesafe", AuthType: "bearer", AuthEnv: "TYPESAFE_API_KEY"},
	}
}

func onboardingPresetDescription(p api.ProviderSummary) string {
	var base string

	switch {
	case p.BrowserAuthLabel != "":
		base = p.BrowserAuthLabel + " (browser sign-in)"
	case p.AuthType == "oauth2":
		base = "Browser OAuth sign-in"
	case p.Name == "ollama":
		base = "Local models (" + defaultOllamaEndpoint + ")"
	case strings.TrimSpace(p.AuthEnv) != "":
		base = "API key (" + strings.TrimSpace(p.AuthEnv) + ")"
	default:
		base = strings.TrimSpace(p.AuthType)
	}

	if len(p.Models) > 0 {
		label := "models"
		if len(p.Models) == 1 {
			label = "model"
		}

		base = strings.TrimSpace(fmt.Sprintf("%s · %d %s", base, len(p.Models), label))
	}

	return base
}

func onboardingPresetStatus(p api.ProviderSummary) string {
	if !p.HasKey {
		return ""
	}

	if p.AuthType == "oauth2" || p.BrowserAuthLabel != "" {
		if p.Account != "" {
			return "✓ " + p.Account
		}

		return "✓ OAuth authenticated"
	}

	return "✓ key detected"
}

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
		desc  string
	}{
		{"view", "Read", "Read files, images, and PDFs"},
		{"ls", "Read", "List directory entries"},
		{"glob", "Read", "Find files by wildcard pattern"},
		{"grep", "Read", "Search file contents with regex"},
		{"tool_search", "Read", "Discover deferred workspace and MCP tools"},
		{"edit", "Write", "Apply targeted literal file edits"},
		{"write", "Write", "Create or overwrite workspace files"},
		{"remove", "Write", "Delete workspace files"},
		{"bash", "Execute", "Run shell commands inside the sandbox"},
		{"web_fetch", "Network", "Fetch web pages and APIs"},
		{"web_search", "Network", "Search the web"},
		{"download", "Network", "Download remote files into the workspace"},
		{"invoke_agent", "Agents", "Spawn autonomous subagents"},
		{"manage_agents", "Agents", "Monitor and steer subagent sessions"},
		{"todos", "Agents", "Maintain session task checklists"},
		{"tasks", "Agents", "Inspect and control background tasks"},
	}

	groupByValue := make(map[string]string, len(availableTools)+len(props.State.Status.GlobalMCPs))
	options := make([]uicomponents.Option, 0, len(availableTools)+len(props.State.Status.GlobalMCPs))
	enabledCount := 0
	disabledCount := 0

	for _, t := range availableTools {
		enabled := !props.State.DisabledTools[t.name]
		glyph := "[x] "

		if enabled {
			enabledCount++
		} else {
			glyph = "[ ] "
			disabledCount++
		}

		groupByValue[t.name] = t.group
		options = append(options, uicomponents.Option{
			Value:       t.name,
			Label:       glyph + t.name,
			Description: t.desc,
		})
	}

	for _, m := range props.State.Status.GlobalMCPs {
		enabled := !props.State.DisabledMCPs[m]
		glyph := "[x] "

		if enabled {
			enabledCount++
		} else {
			glyph = "[ ] "
			disabledCount++
		}

		val := "mcp:" + m
		groupByValue[val] = "MCP"
		options = append(options, uicomponents.Option{
			Value:       val,
			Label:       glyph + m,
			Description: "Global MCP server",
		})
	}

	return Picker.Props(PickerProps{
		Title:    "Which tools can agents use?",
		Subtitle: fmt.Sprintf("%d enabled · %d disabled", enabledCount, disabledCount),
		Options:  options,
		GroupLabel: func(opt uicomponents.Option) string {
			return groupByValue[opt.Value]
		},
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

	type reviewChange struct {
		prefix string
		text   string
		tone   style.Style
	}

	var changes []reviewChange

	provFile := ""
	if props.State.SelectedProvider != "" {
		provFile = props.State.SelectedProvider + ".provider.yaml"
	}

	if props.State.Scope != "user" {
		changes = append(changes, reviewChange{
			prefix: "+ ",
			text:   "WORKSPACE.md",
			tone:   sheet.Success,
		})

		if provFile != "" {
			changes = append(changes, reviewChange{
				prefix: "+ ",
				text:   ".agents/providers/" + provFile,
				tone:   sheet.Success,
			})
		}

		if props.State.APIKey != "" {
			changes = append(changes,
				reviewChange{prefix: "~ ", text: ".env (git-ignored automatically)", tone: sheet.Warning},
				reviewChange{prefix: "~ ", text: ".gitignore (+ .env)", tone: sheet.Warning},
			)
		}
	} else {
		if provFile != "" {
			changes = append(changes, reviewChange{
				prefix: "• ",
				text:   "~/.config/tasksmith/agents/providers/" + provFile,
				tone:   sheet.Secondary,
			})
		}

		if props.State.APIKey != "" {
			changes = append(changes, reviewChange{
				prefix: "• ",
				text:   "~/.config/tasksmith/.env",
				tone:   sheet.Secondary,
			})
		}
	}

	changes = append(changes,
		reviewChange{
			prefix: "• ",
			text:   "~/.config/tasksmith/permissions.json",
			tone:   sheet.Secondary,
		},
		reviewChange{
			prefix: "• ",
			text:   "~/.config/tasksmith/settings.json",
			tone:   sheet.Secondary,
		},
	)

	attrSummary := "disabled"
	if props.State.AttributionEnabled {
		attrSummary = "enabled"
	}

	excluded := countToggledOff(props.State.DisabledTools) + countToggledOff(props.State.DisabledMCPs)
	scopeSummary := onboardingScopeSummary(props.State.Scope)

	providerSummary := ProviderDisplayName(props.State.SelectedProvider, "")
	if props.State.CustomProvider && props.State.ProviderType != "" {
		providerSummary = fmt.Sprintf("%s (%s)", props.State.SelectedProvider, props.State.ProviderType)
	}

	kvItems := []uicomponents.KVItem{
		{Label: "Scope", Value: scopeSummary},
		{Label: "Provider", Value: providerSummary, OmitEmpty: true},
		{Label: "Endpoint", Value: strings.TrimSpace(props.State.Endpoint), OmitEmpty: true},
		{Label: "Credentials", Value: onboardingCredentialsSummary(props.State), OmitEmpty: true},
		{Label: "Mode", Value: string(props.State.DefaultMode)},
		{Label: "Attribution", Value: attrSummary},
	}
	if excluded > 0 && props.State.Scope != "user" {
		kvItems = append(kvItems, uicomponents.KVItem{
			Label: "Exclusions",
			Value: fmt.Sprintf("%d tools/MCPs disabled", excluded),
		})
	}

	startWrite := func() {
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
	}

	goBack := func() {
		if writing() {
			return
		}

		if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
			props.Wizard.OnExit()
		}
	}

	isSaving := writing()
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{
			Keys:     []string{"enter"},
			Hint:     "enter",
			Label:    "Save & start",
			Disabled: isSaving,
			OnPress:  startWrite,
		},
		{
			Keys:     []string{"esc", "escape", "backspace"},
			Hint:     "esc",
			Label:    onboardingCancelBinding(props.State).Label,
			Disabled: isSaving,
			OnPress:  goBack,
		},
	}, !isSaving)

	if isSaving {
		bindings = nil
	}

	return uicomponents.Panel.Props(
		uicomponents.PanelProps{
			Title:    "Review & save",
			Error:    writeError(),
			Bindings: bindings,
		},
		term.Box.Style(
			sheet.Summary,
			uicomponents.KVList.Props(uicomponents.KVListProps{
				Indent: 2,
				Items:  kvItems,
			}),
			term.Box.Style(
				sheet.FileSection,
				term.Box.Style(sheet.Row, term.Span.Style(sheet.Muted, kx.Text("Files to update:"))),
				kx.Map(changes, func(change reviewChange, _ int) kx.Node {
					return term.Box.Style(
						sheet.Row,
						term.Span.Style(change.tone.WhiteSpace(style.WhiteSpacePre), kx.Text("  "+change.prefix)),
						term.Span.Style(sheet.Primary, kx.Text(change.text)),
					)
				}),
			),
			kx.If(isSaving, func() kx.Node {
				return term.Box.Style(
					sheet.FileSection,
					Spinner.Props(SpinnerProps{Text: "Saving configuration…"}),
				)
			}),
		),
	)
})

func nextStepAfterTrust(st onboardingActions, state OnboardingState, closeWizard func()) {
	switch {
	case state.Status.IsConfigured:
		if len(state.Status.MissingCredentials) > 0 {
			st.GoToStep(StepCredentials)
		} else {
			closeWizard()
		}
	case hasConfiguredGlobalProvider(state.Status):
		st.GoToStep(StepProviderSrc)
	default:
		st.GoToStep(StepProviderPick)
	}
}

// countToggledOff reports how many entries in an onboarding toggle map were
// switched off, so the review step can state how many exclusions will be
// written into WORKSPACE.md policies.
func onboardingScopeSummary(scope string) string {
	switch scope {
	case "user":
		return "User (~/.config/tasksmith)"
	case "project":
		return "Project (<project>/.agents)"
	default:
		return "Workspace (.agents)"
	}
}

func onboardingCredentialsSummary(state OnboardingState) string {
	prov := state.SelectedProvider
	if prov == "" {
		return ""
	}

	summary := state.ProviderSummary(prov)
	if prov == "ollama" || (state.CustomProvider && state.ProviderType == "ollama") {
		return "None (local)"
	}

	if state.APIKey != "" {
		envVar := resolvePresetAuthEnv(prov, state.AuthEnv, summary)
		return "API key → " + envVar
	}

	isOAuth := state.AuthType == "oauth2" ||
		(summary != nil && (summary.AuthType == "oauth2" || summary.BrowserAuthLabel != ""))
	if isOAuth {
		if acct := cmp.Or(state.OAuthAccount, summaryAccount(summary)); acct != "" {
			return "OAuth (" + acct + ")"
		}

		if state.OAuthStatus == "authenticated" || (summary != nil && summary.HasKey) {
			return "OAuth authenticated"
		}

		return "Skipped (sign in later with /login)"
	}

	if summary != nil && summary.HasKey {
		envVar := resolvePresetAuthEnv(prov, state.AuthEnv, summary)
		return "Detected in environment (" + envVar + ")"
	}

	return "Skipped (configure later)"
}

func summaryAccount(summary *api.ProviderSummary) string {
	if summary == nil {
		return ""
	}

	return strings.TrimSpace(summary.Account)
}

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
