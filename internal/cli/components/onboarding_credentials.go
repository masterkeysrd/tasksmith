package components

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/loom/auth"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const (
	defaultOllamaEndpoint = "http://localhost:11434"
	verifyProviderTimeout = 15 * time.Second
	oauthPollTimeout      = 5 * time.Second
	oauthCallbackTimeout  = 15 * time.Second
)

var customProviderTypes = []string{
	"openai",
	"anthropic",
	"google-genai",
	"ollama",
	"typesafe",
}

var customProviderSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

type OnboardingCredentialsStyles struct {
	styles.Common
	Body           style.Style
	FieldGroup     style.Style
	FieldLabel     style.Style
	FieldFocused   style.Style
	FieldHint      style.Style
	InputRow       style.Style
	Input          style.Style
	Prompt         style.Style
	TypeControl    style.Style
	TypeRow        style.Style
	TypeActive     style.Style
	TypeFocused    style.Style
	TypeInactive   style.Style
	StatusBanner   style.Style
	SuccessMessage style.Style
}

func NewOnboardingCredentialsStyles(s *theme.Scheme) OnboardingCredentialsStyles {
	common := styles.NewCommon(s)
	prompt := style.S().
		Foreground(s.Color.Icon.Primary).
		Bold(true).
		WhiteSpace(style.WhiteSpacePre)

	return OnboardingCredentialsStyles{
		Common: common,
		Body: common.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)),
		FieldGroup: common.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MarginTop(1),
		FieldLabel: common.Muted.
			WhiteSpace(style.WhiteSpacePre),
		FieldFocused: common.Primary.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		FieldHint: common.Muted.
			WhiteSpace(style.WhiteSpacePre),
		InputRow: common.Row.
			Display(style.DisplayFlex).
			AlignItems(style.AlignCenter).
			Width(style.Pct(100)),
		Input: common.Primary.
			Flex(1).
			MinWidth(style.Cells(0)),
		Prompt:      prompt,
		TypeControl: style.S().Border(false).Padding(0),
		TypeRow: common.Row.
			Display(style.DisplayFlex).
			FlexWrap(style.FlexWrapOn).
			Gap(0, 2),
		TypeActive: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary).
			WhiteSpace(style.WhiteSpacePre),
		TypeFocused: common.Selected.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		TypeInactive: common.Muted.
			WhiteSpace(style.WhiteSpacePre),
		StatusBanner: common.Muted.
			WhiteSpace(style.WhiteSpacePreWrap),
		SuccessMessage: common.Success.
			WhiteSpace(style.WhiteSpacePreWrap),
	}
}

type CredentialsStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var CredentialsStep = kx.FC("CredentialsStep", func(props CredentialsStepProps) kx.Node {
	if props.State.CustomProvider {
		return CustomProviderCredentialsStep.Props(CustomProviderCredentialsStepProps(props))
	}

	prov := props.State.SelectedProvider
	if prov == "" && len(props.State.Status.MissingCredentials) > 0 {
		prov = props.State.Status.MissingCredentials[0]
	}

	summary := props.State.ProviderSummary(prov)
	isOAuth := props.State.AuthType == "oauth2" ||
		(summary != nil && (summary.AuthType == "oauth2" || summary.BrowserAuthLabel != ""))

	switch {
	case isOAuth:
		return OAuthCredentialsStep.Props(OAuthCredentialsStepProps(props))
	case prov == "ollama":
		return OllamaCredentialsStep.Props(OllamaCredentialsStepProps(props))
	default:
		return APIKeyCredentialsStep.Props(APIKeyCredentialsStepProps(props))
	}
})

type apiKeyStepState struct {
	key       string
	verifying bool
	errMsg    string
}

type APIKeyCredentialsStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var APIKeyCredentialsStep = kx.FC("APIKeyCredentialsStep", func(props APIKeyCredentialsStepProps) kx.Node {
	sheet := styles.Use(NewOnboardingCredentialsStyles)

	prov := props.State.SelectedProvider
	if prov == "" && len(props.State.Status.MissingCredentials) > 0 {
		prov = props.State.Status.MissingCredentials[0]
	}

	summary := props.State.ProviderSummary(prov)
	envVar := resolvePresetAuthEnv(prov, props.State.AuthEnv, summary)
	hasDetectedKey := summary != nil && summary.HasKey

	formState, setFormState := kx.UseState(apiKeyStepState{key: props.State.APIKey})
	cur := formState()

	goBack := func() {
		if cur.verifying {
			return
		}

		if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
			props.Wizard.OnExit()
		}
	}

	skip := func() {
		if cur.verifying {
			return
		}

		props.Draft.SetOnboardingCredentials(
			strings.TrimSpace(cur.key),
			props.State.Endpoint,
			props.State.AuthType,
			envVar,
		)
		props.Draft.GoToStep(StepMode)
	}

	verifyAndContinue := func(val string) {
		if cur.verifying {
			return
		}

		trimmed := strings.TrimSpace(val)
		if trimmed == "" && !hasDetectedKey {
			setFormState(apiKeyStepState{
				key:    val,
				errMsg: fmt.Sprintf("Enter an API key for %s or press ctrl+s to skip.", ProviderDisplayName(prov, "")),
			})

			return
		}

		if props.Wizard.Client == nil {
			props.Draft.SetOnboardingCredentials(trimmed, props.State.Endpoint, props.State.AuthType, envVar)
			props.Draft.GoToStep(StepMode)

			return
		}

		setFormState(apiKeyStepState{
			key:       val,
			verifying: true,
		})

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), verifyProviderTimeout)
			defer cancel()

			resp, err := props.Wizard.Client.VerifyProvider(ctx, api.VerifyProviderRequest{
				Provider: prov,
				APIKey:   trimmed,
				Endpoint: props.State.Endpoint,
				AuthType: props.State.AuthType,
				AuthEnv:  envVar,
			})
			if err != nil {
				setFormState(apiKeyStepState{
					key:    val,
					errMsg: "Verification failed: " + err.Error(),
				})

				return
			}

			if !resp.Valid {
				msg := cmp.Or(strings.TrimSpace(resp.ErrorMessage), "Credentials could not be verified.")
				setFormState(apiKeyStepState{
					key:    val,
					errMsg: msg,
				})

				return
			}

			props.Draft.SetOnboardingCredentials(trimmed, props.State.Endpoint, props.State.AuthType, envVar)
			props.Draft.GoToStep(StepMode)
		}()
	}

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{
			Hint:     "enter",
			Label:    "Verify & continue",
			Disabled: cur.verifying,
		},
		{
			Keys:     []string{"ctrl+s"},
			Hint:     "ctrl+s",
			Label:    "Skip for now",
			Disabled: cur.verifying,
			OnPress:  skip,
		},
		{
			Keys:     []string{"esc", "escape"},
			Hint:     "esc",
			Label:    onboardingCancelBinding(props.State).Label,
			Disabled: cur.verifying,
			OnPress:  goBack,
		},
	}, !cur.verifying)

	if cur.verifying {
		bindings = nil
	}

	subtitle := fmt.Sprintf("Saved to .env as %s (git-ignored automatically).", envVar)
	if props.State.Scope == "user" {
		subtitle = fmt.Sprintf("Saved to ~/.config/tasksmith/.env as %s (never written to YAML).", envVar)
	}

	placeholder := "Paste your API key…"
	if hasDetectedKey {
		placeholder = "Leave blank to keep detected key, or paste a new one…"
	}

	return uicomponents.Panel.Props(
		uicomponents.PanelProps{
			Title:    fmt.Sprintf("Configure %s credentials", ProviderDisplayName(prov, "")),
			Bindings: bindings,
		},
		term.Box.Style(
			sheet.Body,
			term.Box.Style(sheet.Row, term.Span.Style(sheet.StatusBanner, kx.Text(subtitle))),
			kx.If(hasDetectedKey, func() kx.Node {
				return term.Box.Style(
					sheet.Row,
					term.Span.Style(
						sheet.SuccessMessage,
						kx.Textf("✓ %s detected in your environment.", envVar),
					),
				)
			}),
			term.Box.Style(
				sheet.FieldGroup,
				uicomponents.InlineInput.Props(uicomponents.InlineInputProps{
					Label:       envVar,
					Value:       cur.key,
					Placeholder: placeholder,
					Password:    true,
					Error:       cur.errMsg,
					Disabled:    cur.verifying,
					OnChange: func(next string) {
						setFormState(apiKeyStepState{key: next})
					},
					OnSubmit: verifyAndContinue,
					OnCancel: goBack,
				}),
			),
			kx.If(cur.verifying, func() kx.Node {
				return term.Box.Style(
					sheet.FieldGroup,
					Spinner.Props(SpinnerProps{Text: "Verifying credentials…"}),
				)
			}),
		),
	)
})

type ollamaStepState struct {
	endpoint  string
	verifying bool
	errMsg    string
}

type OllamaCredentialsStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var OllamaCredentialsStep = kx.FC("OllamaCredentialsStep", func(props OllamaCredentialsStepProps) kx.Node {
	sheet := styles.Use(NewOnboardingCredentialsStyles)
	initialEndpoint := cmp.Or(strings.TrimSpace(props.State.Endpoint), defaultOllamaEndpoint)

	formState, setFormState := kx.UseState(ollamaStepState{endpoint: initialEndpoint})
	cur := formState()

	goBack := func() {
		if cur.verifying {
			return
		}

		if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
			props.Wizard.OnExit()
		}
	}

	saveAndContinue := func(endpoint string) {
		trimmed := strings.TrimSpace(endpoint)
		if trimmed == defaultOllamaEndpoint {
			trimmed = ""
		}

		props.Draft.SetOnboardingCredentials("", trimmed, "none", "")
		props.Draft.GoToStep(StepMode)
	}

	skip := func() {
		if cur.verifying {
			return
		}

		saveAndContinue(cur.endpoint)
	}

	testAndContinue := func(val string) {
		if cur.verifying {
			return
		}

		endpoint := cmp.Or(strings.TrimSpace(val), defaultOllamaEndpoint)
		if !isHTTPURL(endpoint) {
			setFormState(ollamaStepState{
				endpoint: val,
				errMsg:   "Endpoint must start with http:// or https://.",
			})

			return
		}

		if props.Wizard.Client == nil {
			saveAndContinue(endpoint)

			return
		}

		setFormState(ollamaStepState{
			endpoint:  val,
			verifying: true,
		})

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), verifyProviderTimeout)
			defer cancel()

			resp, err := props.Wizard.Client.VerifyProvider(ctx, api.VerifyProviderRequest{
				Provider: "ollama",
				Endpoint: endpoint,
			})
			if err != nil {
				setFormState(ollamaStepState{
					endpoint: val,
					errMsg:   "Could not reach Ollama: " + err.Error(),
				})

				return
			}

			if !resp.Valid {
				msg := cmp.Or(strings.TrimSpace(resp.ErrorMessage), "Ollama server did not respond.")
				setFormState(ollamaStepState{
					endpoint: val,
					errMsg:   msg,
				})

				return
			}

			saveAndContinue(endpoint)
		}()
	}

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{
			Hint:     "enter",
			Label:    "Test & continue",
			Disabled: cur.verifying,
		},
		{
			Keys:     []string{"ctrl+s"},
			Hint:     "ctrl+s",
			Label:    "Skip test",
			Disabled: cur.verifying,
			OnPress:  skip,
		},
		{
			Keys:     []string{"esc", "escape"},
			Hint:     "esc",
			Label:    onboardingCancelBinding(props.State).Label,
			Disabled: cur.verifying,
			OnPress:  goBack,
		},
	}, !cur.verifying)

	if cur.verifying {
		bindings = nil
	}

	return uicomponents.Panel.Props(
		uicomponents.PanelProps{
			Title:    "Configure Ollama",
			Bindings: bindings,
		},
		term.Box.Style(
			sheet.Body,
			term.Box.Style(
				sheet.Row,
				term.Span.Style(
					sheet.StatusBanner,
					kx.Text("Confirm the local or remote Ollama server URL, or skip the connection check."),
				),
			),
			term.Box.Style(
				sheet.FieldGroup,
				uicomponents.InlineInput.Props(uicomponents.InlineInputProps{
					Label:       "Ollama endpoint",
					Value:       cur.endpoint,
					Placeholder: defaultOllamaEndpoint,
					Error:       cur.errMsg,
					Disabled:    cur.verifying,
					OnChange: func(next string) {
						setFormState(ollamaStepState{endpoint: next})
					},
					OnSubmit: testAndContinue,
					OnCancel: goBack,
				}),
			),
			kx.If(cur.verifying, func() kx.Node {
				return term.Box.Style(
					sheet.FieldGroup,
					Spinner.Props(SpinnerProps{Text: "Checking Ollama server…"}),
				)
			}),
		),
	)
})

const (
	customFieldName = iota
	customFieldType
	customFieldEndpoint
	customFieldAuthEnv
	customFieldAPIKey
)

type customProviderDraft struct {
	focused      int
	name         string
	providerType string
	endpoint     string
	authEnv      string
	apiKey       string
	errMsg       string
}

type CustomProviderCredentialsStepProps struct {
	Draft  onboardingActions
	Wizard OnboardingWizardProps
	State  OnboardingState
}

var CustomProviderCredentialsStep = kx.FC(
	"CustomProviderCredentialsStep",
	func(props CustomProviderCredentialsStepProps) kx.Node {
		sheet := styles.Use(NewOnboardingCredentialsStyles)
		initialType := cmp.Or(strings.TrimSpace(props.State.ProviderType), customProviderTypes[0])

		draftState, setDraftState := kx.UseState(customProviderDraft{
			focused:      customFieldName,
			name:         props.State.SelectedProvider,
			providerType: initialType,
			endpoint:     props.State.Endpoint,
			authEnv:      props.State.AuthEnv,
			apiKey:       props.State.APIKey,
		})
		cur := draftState()

		focusMgr := trail.UseFocusManager()
		firstRef := kx.UseRef[dom.Element](nil)
		trail.UseFocus(firstRef, trail.FocusOptions{AutoFocus: true, IsActive: true})

		setFocused := func(field int) {
			setDraftState.Update(func(d customProviderDraft) customProviderDraft {
				d.focused = field
				return d
			})
		}

		goBack := func() {
			if !props.Draft.GoBack() && props.Wizard.OnExit != nil {
				props.Wizard.OnExit()
			}
		}

		cycleType := func(delta int) {
			setDraftState.Update(func(d customProviderDraft) customProviderDraft {
				idx := max(slices.Index(customProviderTypes, d.providerType), 0)

				d.providerType = customProviderTypes[(idx+delta+len(customProviderTypes))%len(customProviderTypes)]
				d.errMsg = ""

				return d
			})
		}

		submit := func() {
			d := draftState()
			name := strings.TrimSpace(d.name)
			provType := cmp.Or(strings.TrimSpace(d.providerType), customProviderTypes[0])
			endpoint := strings.TrimSpace(d.endpoint)
			authEnv := strings.ToUpper(strings.TrimSpace(d.authEnv))
			apiKey := strings.TrimSpace(d.apiKey)

			if errMsg := validateCustomProviderDraft(name, provType, endpoint); errMsg != "" {
				setDraftState.Update(func(s customProviderDraft) customProviderDraft {
					s.errMsg = errMsg
					return s
				})

				return
			}

			if endpoint == "" && provType == "ollama" {
				endpoint = defaultOllamaEndpoint
			}

			if authEnv == "" && apiKey != "" {
				authEnv = deriveAuthEnvName(name)
			}

			props.Draft.SetOnboardingCustomProvider(name, provType, endpoint, authEnv, apiKey)
			props.Draft.GoToStep(StepMode)
		}

		handleKey := func(ke *event.KeyEvent) {
			switch {
			case ke.MatchString("down", "ctrl+n"):
				ke.PreventDefault()
				ke.StopPropagation()
				focusMgr.FocusNext()
			case ke.MatchString("up", "ctrl+p"):
				ke.PreventDefault()
				ke.StopPropagation()
				focusMgr.FocusPrevious()
			case ke.MatchString("enter"):
				ke.PreventDefault()
				ke.StopPropagation()
				submit()
			case ke.MatchString("esc", "escape"):
				ke.PreventDefault()
				ke.StopPropagation()
				goBack()
			}
		}

		bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
			{Hint: "↑/↓ or tab", Label: "Navigate"},
			{Hint: "←/→", Label: "Type"},
			{Hint: "enter", Label: "Continue"},
			{
				Keys:    []string{"esc", "escape"},
				Hint:    "esc",
				Label:   onboardingCancelBinding(props.State).Label,
				OnPress: goBack,
			},
		}, true)

		authEnvHint := "leave blank to derive <NAME>_API_KEY"
		if trimmedName := strings.TrimSpace(cur.name); trimmedName != "" {
			authEnvHint = "leave blank to use " + deriveAuthEnvName(trimmedName)
		}

		endpointHint := "https://api.example.com/v1"
		if cur.providerType == "ollama" {
			endpointHint = defaultOllamaEndpoint
		}

		renderFieldHeader := func(field int, label, hint string) kx.Node {
			focused := cur.focused == field
			gutter := "  "
			labelStyle := sheet.FieldLabel

			if focused {
				gutter = "❯ "
				labelStyle = sheet.FieldFocused
			}

			return term.Box.Style(
				sheet.InputRow,
				term.Span.Style(sheet.Prompt, kx.Text(gutter)),
				term.Span.Style(labelStyle, kx.Text(label)),
				kx.If(focused && hint != "", func() kx.Node {
					return term.Span.Style(sheet.FieldHint, kx.Text("   "+hint))
				}),
			)
		}

		renderInput := func(
			field int,
			label string,
			ref kx.Ref[dom.Element],
			val, placeholder string,
			password bool,
			onChange func(string),
		) kx.Node {
			return term.Box.Style(
				sheet.FieldGroup,
				renderFieldHeader(field, label, ""),
				term.Box.Style(
					sheet.InputRow,
					term.Span.Style(sheet.FieldLabel, kx.Text("  ")),
					term.Input(term.InputProps{
						Ref:              ref,
						Value:            val,
						Placeholder:      placeholder,
						PlaceholderStyle: sheet.Muted,
						Password:         password,
						Style:            sheet.Input,
						OnValueChange:    onChange,
						OnFocus:          func(*event.FocusEvent) { setFocused(field) },
						OnKeyDownCapture: handleKey,
					}),
				),
			)
		}

		typeFocused := cur.focused == customFieldType

		return uicomponents.Panel.Props(
			uicomponents.PanelProps{
				Title:    "Configure custom provider",
				Error:    cur.errMsg,
				Bindings: bindings,
			},
			term.Box.Style(
				sheet.Body,
				term.Box.Style(
					sheet.Row,
					term.Span.Style(
						sheet.StatusBanner,
						kx.Text(
							"Connect any OpenAI-compatible, Anthropic, Google GenAI, Ollama, or TypeSafe endpoint.",
						),
					),
				),
				renderInput(
					customFieldName,
					"Name",
					firstRef,
					cur.name,
					"lowercase slug (e.g. openrouter, litellm, vllm)",
					false,
					func(next string) {
						setDraftState.Update(func(d customProviderDraft) customProviderDraft {
							d.name = next
							d.errMsg = ""

							return d
						})
					},
				),
				term.Box.Style(
					sheet.FieldGroup,
					renderFieldHeader(customFieldType, "Provider type", "(←/→ to change)"),
					term.Box.Style(
						sheet.InputRow,
						term.Span.Style(sheet.FieldLabel, kx.Text("  ")),
						term.Button(
							term.ButtonProps{
								Style:   sheet.TypeControl,
								OnFocus: func(*event.FocusEvent) { setFocused(customFieldType) },
								OnClick: func(*event.MouseEvent) { cycleType(1) },
								OnKeyDownCapture: func(ke *event.KeyEvent) {
									switch {
									case ke.MatchString("left", "h"):
										ke.PreventDefault()
										ke.StopPropagation()
										cycleType(-1)
									case ke.MatchString("right", "l", "space"):
										ke.PreventDefault()
										ke.StopPropagation()
										cycleType(1)
									default:
										handleKey(ke)
									}
								},
							},
							term.Box.Style(
								sheet.TypeRow,
								kx.Map(customProviderTypes, func(pt string, _ int) kx.Node {
									if pt == cur.providerType {
										if typeFocused {
											return term.Span.Style(sheet.TypeFocused, kx.Text("◀ ["+pt+"] ▶"))
										}

										return term.Span.Style(sheet.TypeActive, kx.Text("["+pt+"]"))
									}

									return term.Span.Style(sheet.TypeInactive, kx.Text(pt))
								}),
							),
						),
					),
				),
				renderInput(
					customFieldEndpoint,
					"Endpoint",
					nil,
					cur.endpoint,
					endpointHint,
					false,
					func(next string) {
						setDraftState.Update(func(d customProviderDraft) customProviderDraft {
							d.endpoint = next
							d.errMsg = ""

							return d
						})
					},
				),
				renderInput(
					customFieldAuthEnv,
					"Auth env var (optional)",
					nil,
					cur.authEnv,
					authEnvHint,
					false,
					func(next string) {
						setDraftState.Update(func(d customProviderDraft) customProviderDraft {
							d.authEnv = next
							d.errMsg = ""

							return d
						})
					},
				),
				renderInput(
					customFieldAPIKey,
					"API key (optional)",
					nil,
					cur.apiKey,
					"stored only in .env, never written to YAML",
					true,
					func(next string) {
						setDraftState.Update(func(d customProviderDraft) customProviderDraft {
							d.apiKey = next
							d.errMsg = ""

							return d
						})
					},
				),
			),
		)
	},
)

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
	summary := props.State.ProviderSummary(prov)
	browserOnly := summary != nil && summary.BrowserAuthLabel != ""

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
			BrowserOnly:  browserOnly,
		})
	}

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
	BrowserOnly  bool
}

var OAuthWaiter = kx.FC("OAuthWaiter", func(props OAuthWaiterProps) kx.Node {
	st := props.Draft
	titleName := ProviderDisplayName(props.Provider, "")
	defaultStatus := fmt.Sprintf("Waiting for %s authorization in the browser…", titleName)
	statusText, setStatusText := kx.UseState("")

	polling := kx.UseRef(&atomic.Bool{})
	alive := kx.UseRef(&atomic.Bool{})
	alive.Current.Store(true)

	kx.UseEffectCleanup(func() func() {
		alive.Current.Store(true)

		return func() {
			alive.Current.Store(false)
		}
	})

	kx.UseInterval(func() {
		if props.Client == nil || !polling.Current.CompareAndSwap(false, true) {
			return
		}

		go func() {
			defer polling.Current.Store(false)

			ctx, cancel := context.WithTimeout(context.Background(), oauthPollTimeout)
			defer cancel()

			resp, err := props.Client.GetProviderAuthStatus(ctx, props.Provider)
			if !alive.Current.Load() || err != nil || resp == nil {
				return
			}

			switch resp.Status {
			case "authenticated":
				st.SetOnboardingOAuth("authenticated", "", resp.Account, "")
				st.GoToStep(StepMode)
			case "error":
				st.SetOnboardingOAuth("error", "", "", resp.Error)
			}
		}()
	}, 500*time.Millisecond)

	submitCallback := func(callbackURL string) {
		if props.Client == nil {
			return
		}

		setStatusText("Submitting callback URL…")

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), oauthCallbackTimeout)
			defer cancel()

			resp, err := props.Client.CompleteProviderAuth(
				ctx,
				props.Provider,
				api.ProviderAuthCallbackRequest{CallbackURL: callbackURL},
			)

			if !alive.Current.Load() {
				return
			}

			if err != nil {
				setStatusText("Callback failed: " + err.Error())
				return
			}

			if resp != nil && resp.Status == "authenticated" {
				st.SetOnboardingOAuth("authenticated", "", resp.Account, "")
				st.GoToStep(StepMode)

				return
			}

			if resp != nil && resp.Error != "" {
				setStatusText("Callback failed: " + resp.Error)
				return
			}

			setStatusText(defaultStatus)
		}()
	}

	return uicomponents.OAuthPrompt.Props(uicomponents.OAuthPromptProps{
		Title:       fmt.Sprintf("Authenticating with %s", titleName),
		AuthURL:     props.OAuthAuthURL,
		Status:      cmp.Or(statusText(), defaultStatus),
		BrowserOnly: props.BrowserOnly,
		EscLabel:    "Cancel",
		OnSubmit:    submitCallback,
		OnClose: func() {
			st.SetOnboardingOAuth("idle", "", "", "")
		},
	})
})

func resolvePresetAuthEnv(provider, draftEnv string, summary *api.ProviderSummary) string {
	if trimmed := strings.TrimSpace(draftEnv); trimmed != "" {
		return strings.ToUpper(trimmed)
	}

	if summary != nil && strings.TrimSpace(summary.AuthEnv) != "" {
		return strings.TrimSpace(summary.AuthEnv)
	}

	if provider == "google-genai" {
		return "GOOGLE_API_KEY"
	}

	return deriveAuthEnvName(provider)
}

func deriveAuthEnvName(name string) string {
	cleaned := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(name), "-", "_"))
	if cleaned == "" {
		return "API_KEY"
	}

	return cleaned + "_API_KEY"
}

func validateCustomProviderDraft(name, providerType, endpoint string) string {
	if name == "" {
		return "A provider name is required (lowercase slug, e.g. openrouter)."
	}

	if !customProviderSlugPattern.MatchString(name) {
		return "Name must use lowercase letters, digits, hyphens, or underscores."
	}

	if !slices.Contains(customProviderTypes, providerType) {
		return "Select a supported provider type."
	}

	if endpoint == "" {
		if providerType == "ollama" {
			return ""
		}

		return "An endpoint URL is required (e.g. https://api.example.com/v1)."
	}

	if !isHTTPURL(endpoint) {
		return "Endpoint must start with http:// or https://."
	}

	return ""
}

func isHTTPURL(raw string) bool {
	return strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://")
}
