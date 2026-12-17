package command

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const (
	customProviderPresetRow  = "__custom"
	providerAddOllamaDefault = "http://localhost:11434"
)

var (
	providerAddCustomTypes = []string{
		"openai",
		"anthropic",
		"google-genai",
		"ollama",
		"typesafe",
	}
	providerAddSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

type ProvidersAddStyles struct {
	styles.Common
	Body          style.Style
	FieldGroup    style.Style
	FieldLabel    style.Style
	FieldFocused  style.Style
	FieldHint     style.Style
	InputRow      style.Style
	Input         style.Style
	Prompt        style.Style
	OptionControl style.Style
	OptionRow     style.Style
	OptionActive  style.Style
	OptionFocused style.Style
	OptionMuted   style.Style
	Subtitle      style.Style
}

func NewProvidersAddStyles(s *theme.Scheme) ProvidersAddStyles {
	common := styles.NewCommon(s)
	prompt := style.S().
		Foreground(s.Color.Icon.Primary).
		Bold(true).
		WhiteSpace(style.WhiteSpacePre)

	return ProvidersAddStyles{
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
		Prompt:        prompt,
		OptionControl: style.S().Border(false).Padding(0),
		OptionRow: common.Row.
			Display(style.DisplayFlex).
			FlexWrap(style.FlexWrapOn).
			Gap(0, 2),
		OptionActive: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary).
			WhiteSpace(style.WhiteSpacePre),
		OptionFocused: common.Selected.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		OptionMuted: common.Muted.
			WhiteSpace(style.WhiteSpacePre),
		Subtitle: common.Muted.
			WhiteSpace(style.WhiteSpacePreWrap),
	}
}

type ProvidersAddPaneProps struct {
	Busy      bool
	Client    *client.Client
	Existing  []api.WorkspaceProvider
	OnBack    func()
	OnCreated func(created api.WorkspaceProvider, verdict string)
}

var ProvidersAddPane = kx.FC("ProvidersAddPane", func(props ProvidersAddPaneProps) kx.Node {
	selection, setSelection := kx.UseState[*api.ProviderSummary](nil)
	scope, setScope := kx.UseState("workspace")
	presets := queries.UseProviderPresets(props.Client)

	if preset := selection(); preset != nil {
		formProps := props
		formProps.OnBack = func() { setSelection(nil) }

		return ProviderAddForm.Props(ProviderAddFormProps{
			ProvidersAddPaneProps: formProps,
			Preset:                *preset,
			Scope:                 scope(),
			OnScope:               setScope,
		})
	}

	if presets.IsLoading {
		return uicomponents.Panel.Props(uicomponents.PanelProps{Title: "Loading provider presets…"})
	}

	configured := make(map[string]api.WorkspaceProvider, len(props.Existing))
	for _, p := range props.Existing {
		configured[p.Name] = p
	}

	options := make([]uicomponents.Option, 0, len(presets.Data)+1)
	for _, p := range presets.Data {
		desc := providerPresetDescription(p)
		if existing, ok := configured[p.Name]; ok {
			tag := "✓ configured"
			if scopeLabel := providerScopeName(existing); scopeLabel != "" {
				tag = "✓ configured (" + scopeLabel + ")"
			}

			desc = strings.TrimSpace(desc + "    [" + tag + "]")
		}

		options = append(options, uicomponents.Option{
			Value:       p.Name,
			Label:       components.ProviderDisplayName(p.Name, p.DisplayName),
			Description: desc,
			Search:      strings.TrimSpace(p.Name + " " + p.DisplayName + " " + p.AuthEnv),
		})
	}

	options = append(options, uicomponents.Option{
		Value:       customProviderPresetRow,
		Label:       "Custom provider…",
		Description: "OpenAI-compatible, Anthropic, Gemini, Ollama, or TypeSafe",
		Search:      "custom endpoint openai anthropic gemini ollama",
	})

	picker := components.NewPicker("Add provider", options, func(opt uicomponents.Option) {
		if opt.Value == customProviderPresetRow {
			setSelection(&api.ProviderSummary{})
			return
		}

		for _, p := range presets.Data {
			if p.Name == opt.Value {
				setSelection(&p)
				return
			}
		}
	})

	picker.Subtitle = "Pick a built-in preset or author a custom manifest"
	if presets.Error != nil {
		picker.Subtitle = "Failed to load presets: " + presets.Error.Error()
	}

	picker.Filterable = true
	picker.FilterSafeKeys = true
	picker.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Continue"},
		{Key: "esc", Label: "Back"},
	}
	picker.OnCancel = props.OnBack

	return components.Picker.Props(picker)
})

const (
	addFieldScope = iota
	addFieldName
	addFieldType
	addFieldEndpoint
	addFieldAuthEnv
	addFieldAPIKey
)

type providerAddDraft struct {
	focused   int
	name      string
	provType  string
	endpoint  string
	authEnv   string
	apiKey    string
	fieldErrs map[string]string
	rootErr   string
}

type ProviderAddFormProps struct {
	ProvidersAddPaneProps
	Preset  api.ProviderSummary
	Scope   string
	OnScope func(string)
}

var ProviderAddForm = kx.FC("ProviderAddForm", func(props ProviderAddFormProps) kx.Node {
	sheet := styles.Use(NewProvidersAddStyles)
	isCustom := props.Preset.Name == ""
	browserOnly := props.Preset.BrowserAuthLabel != ""

	initialType := props.Preset.Name
	if isCustom {
		initialType = providerAddCustomTypes[0]
	}

	creating, setCreating := kx.UseState(false)
	draftState, setDraftState := kx.UseState(providerAddDraft{
		focused:  addFieldScope,
		name:     props.Preset.Name,
		provType: initialType,
		authEnv:  props.Preset.AuthEnv,
	})
	cur := draftState()
	saving := creating() || props.Busy

	create := queries.UseCreateProvider(props.Client)
	focusMgr := trail.UseFocusManager()
	firstRef := kx.UseRef[dom.Element](nil)
	trail.UseFocus(firstRef, trail.FocusOptions{AutoFocus: true, IsActive: !saving})

	setFocused := func(field int) {
		setDraftState.Update(func(d providerAddDraft) providerAddDraft {
			d.focused = field
			return d
		})
	}

	toggleScope := func() {
		if saving || props.OnScope == nil {
			return
		}

		if props.Scope == "user" {
			props.OnScope("workspace")
			return
		}

		props.OnScope("user")
	}

	cycleType := func(delta int) {
		if saving {
			return
		}

		setDraftState.Update(func(d providerAddDraft) providerAddDraft {
			idx := max(slices.Index(providerAddCustomTypes, d.provType), 0)

			d.provType = providerAddCustomTypes[(idx+delta+len(providerAddCustomTypes))%len(providerAddCustomTypes)]
			d.fieldErrs = nil
			d.rootErr = ""

			return d
		})
	}

	submit := func() {
		if saving || props.Client == nil {
			return
		}

		d := draftState()
		name := strings.TrimSpace(d.name)
		provType := strings.TrimSpace(d.provType)
		endpoint := strings.TrimSpace(d.endpoint)
		authEnv := strings.ToUpper(strings.TrimSpace(d.authEnv))
		apiKey := strings.TrimSpace(d.apiKey)

		if !isCustom {
			provType = props.Preset.Name
		}

		if browserOnly {
			name = props.Preset.Name
		}

		if errs := validateProviderAdd(providerAddFormData{
			Scope:    props.Scope,
			Name:     name,
			Type:     provType,
			Endpoint: endpoint,
			AuthEnv:  authEnv,
			APIKey:   apiKey,
		}, isCustom); len(errs) > 0 {
			setDraftState.Update(func(s providerAddDraft) providerAddDraft {
				s.fieldErrs = errs
				s.rootErr = ""

				return s
			})

			return
		}

		if isCustom && endpoint == "" && provType == "ollama" {
			endpoint = providerAddOllamaDefault
		}

		req := api.CreateProviderRequest{
			Scope: props.Scope,
			Name:  name,
			Type:  provType,
		}
		if !browserOnly {
			req.Endpoint = endpoint
			req.AuthEnv = authEnv
			req.APIKey = apiKey
		}

		setCreating(true)
		setDraftState.Update(func(s providerAddDraft) providerAddDraft {
			s.fieldErrs = nil
			s.rootErr = ""

			return s
		})

		go func() {
			ctx := context.Background()
			result, err := create(ctx, queries.ProviderCreate{
				Request:     req,
				BrowserOnly: browserOnly,
			})

			setCreating(false)

			if err != nil {
				setDraftState.Update(func(s providerAddDraft) providerAddDraft {
					s.rootErr = "Failed to create provider: " + err.Error()
					return s
				})

				return
			}

			if props.OnCreated != nil {
				props.OnCreated(result.Provider, result.Verdict)
			}
		}()
	}

	goBack := func() {
		if saving {
			return
		}

		if props.OnBack != nil {
			props.OnBack()
		}
	}

	handleKey := func(ke *event.KeyEvent) {
		switch {
		case !browserOnly && ke.MatchString("down", "ctrl+n"):
			ke.PreventDefault()
			ke.StopPropagation()
			focusMgr.FocusNext()
		case !browserOnly && ke.MatchString("up", "ctrl+p"):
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

	var keyActions []uicomponents.KeyAction
	if !browserOnly {
		keyActions = append(keyActions, uicomponents.KeyAction{
			Hint:     "↑/↓ or tab",
			Label:    "Navigate",
			Disabled: saving,
		})
	}

	switchHintLabel := "Scope"
	if cur.focused == addFieldType {
		switchHintLabel = "Type"
	}

	keyActions = append(keyActions,
		uicomponents.KeyAction{
			Hint:     "←/→",
			Label:    switchHintLabel,
			Disabled: saving,
		},
		uicomponents.KeyAction{
			Hint:     "enter",
			Label:    "Create provider",
			Disabled: saving,
		},
		uicomponents.KeyAction{
			Keys:     []string{"esc", "escape"},
			Hint:     "esc",
			Label:    "Back",
			Disabled: saving,
			OnPress:  goBack,
		},
	)

	bindings := uicomponents.UseKeyMap(keyActions, !saving)
	if saving {
		bindings = nil
	}

	title := firstNonEmpty(props.Preset.Name, "custom")
	subtitle := ""

	if browserOnly {
		title = components.ProviderDisplayName(props.Preset.Name, props.Preset.DisplayName)
		subtitle = "Fixed browser OAuth preset · sign in opens right after creating."
	} else if !isCustom {
		title = components.ProviderDisplayName(props.Preset.Name, props.Preset.DisplayName)
	}

	scopePath := ".agents/providers"
	if props.Scope == "user" {
		scopePath = "~/.config/tasksmith/agents/providers"
	}

	renderFieldHeader := func(field int, label, hint string) kx.Node {
		focused := !saving && cur.focused == field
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
		keyName, label, val, placeholder string,
		password bool,
		onChange func(string),
	) kx.Node {
		errText := cur.fieldErrs[keyName]

		return term.Box.Style(
			sheet.FieldGroup,
			renderFieldHeader(field, label, ""),
			term.Box.Style(
				sheet.InputRow,
				term.Span.Style(sheet.FieldLabel, kx.Text("  ")),
				term.Input(term.InputProps{
					ID:               "provider-add-" + keyName,
					Name:             keyName,
					Value:            val,
					Placeholder:      placeholder,
					PlaceholderStyle: sheet.Muted,
					Password:         password,
					Disabled:         saving,
					Style:            sheet.Input,
					OnValueChange:    onChange,
					OnFocus:          func(*event.FocusEvent) { setFocused(field) },
					OnKeyDownCapture: handleKey,
				}),
			),
			kx.If(errText != "", func() kx.Node {
				return term.Box.Style(
					sheet.InputRow,
					term.Span.Style(sheet.FieldLabel, kx.Text("  ")),
					term.Span.Style(sheet.Error, kx.Text(errText)),
				)
			}),
		)
	}

	scopeFocused := !saving && cur.focused == addFieldScope
	typeFocused := !saving && cur.focused == addFieldType

	scopeOptions := []struct {
		id    string
		label string
	}{
		{"workspace", "Workspace"},
		{"user", "User"},
	}

	endpointHint := "leave empty to use the preset endpoint"
	if isCustom {
		endpointHint = "https://api.example.com/v1"
		if cur.provType == "ollama" {
			endpointHint = providerAddOllamaDefault
		}
	}

	authEnvHint := "leave empty to derive <NAME>_API_KEY"
	if trimmedName := strings.TrimSpace(cur.name); isCustom && trimmedName != "" {
		authEnvHint = "leave empty to derive " +
			strings.ToUpper(strings.ReplaceAll(trimmedName, "-", "_")) + "_API_KEY"
	}

	return uicomponents.Panel.Props(
		uicomponents.PanelProps{
			Title:    "Add provider · " + title,
			Error:    cur.rootErr,
			Bindings: bindings,
		},
		term.Box.Style(
			sheet.Body,
			kx.If(subtitle != "", func() kx.Node {
				return term.Box.Style(sheet.Row, term.Span.Style(sheet.Subtitle, kx.Text(subtitle)))
			}),
			term.Box.Style(
				sheet.FieldGroup,
				renderFieldHeader(addFieldScope, "Scope", "(←/→ to change)"),
				term.Box.Style(
					sheet.InputRow,
					term.Span.Style(sheet.FieldLabel, kx.Text("  ")),
					term.Button(
						term.ButtonProps{
							Ref:      firstRef,
							Disabled: saving,
							Style:    sheet.OptionControl,
							OnFocus:  func(*event.FocusEvent) { setFocused(addFieldScope) },
							OnClick:  func(*event.MouseEvent) { toggleScope() },
							OnKeyDownCapture: func(ke *event.KeyEvent) {
								switch {
								case ke.MatchString("left", "right", "h", "l", "space"):
									ke.PreventDefault()
									ke.StopPropagation()
									toggleScope()
								default:
									handleKey(ke)
								}
							},
						},
						term.Box.Style(
							sheet.OptionRow,
							kx.Map(scopeOptions, func(opt struct{ id, label string }, _ int) kx.Node {
								if opt.id == props.Scope {
									if scopeFocused {
										return term.Span.Style(sheet.OptionFocused, kx.Text("◀ ["+opt.label+"] ▶"))
									}

									return term.Span.Style(sheet.OptionActive, kx.Text("["+opt.label+"]"))
								}

								return term.Span.Style(sheet.OptionMuted, kx.Text(opt.label))
							}),
							term.Span.Style(sheet.OptionMuted, kx.Text("("+scopePath+")")),
						),
					),
				),
			),
			kx.If(!browserOnly, func() kx.Node {
				return kx.Fragment(
					renderInput(
						addFieldName,
						"name",
						"Name",
						cur.name,
						"lowercase slug; the manifest file name",
						false,
						func(next string) {
							setDraftState.Update(func(d providerAddDraft) providerAddDraft {
								d.name = next
								d.fieldErrs = nil
								d.rootErr = ""

								return d
							})
						},
					),
					kx.If(isCustom, func() kx.Node {
						return term.Box.Style(
							sheet.FieldGroup,
							renderFieldHeader(addFieldType, "Provider type", "(←/→ to change)"),
							term.Box.Style(
								sheet.InputRow,
								term.Span.Style(sheet.FieldLabel, kx.Text("  ")),
								term.Button(
									term.ButtonProps{
										Disabled: saving,
										Style:    sheet.OptionControl,
										OnFocus:  func(*event.FocusEvent) { setFocused(addFieldType) },
										OnClick:  func(*event.MouseEvent) { cycleType(1) },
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
										sheet.OptionRow,
										kx.Map(providerAddCustomTypes, func(pt string, _ int) kx.Node {
											if pt == cur.provType {
												if typeFocused {
													return term.Span.Style(sheet.OptionFocused, kx.Text("◀ ["+pt+"] ▶"))
												}

												return term.Span.Style(sheet.OptionActive, kx.Text("["+pt+"]"))
											}

											return term.Span.Style(sheet.OptionMuted, kx.Text(pt))
										}),
									),
								),
							),
						)
					}),
					renderInput(
						addFieldEndpoint,
						"endpoint",
						"Endpoint",
						cur.endpoint,
						endpointHint,
						false,
						func(next string) {
							setDraftState.Update(func(d providerAddDraft) providerAddDraft {
								d.endpoint = next
								d.fieldErrs = nil
								d.rootErr = ""

								return d
							})
						},
					),
					renderInput(
						addFieldAuthEnv,
						"auth_env",
						"Auth env var",
						cur.authEnv,
						authEnvHint,
						false,
						func(next string) {
							setDraftState.Update(func(d providerAddDraft) providerAddDraft {
								d.authEnv = next
								d.fieldErrs = nil
								d.rootErr = ""

								return d
							})
						},
					),
					renderInput(
						addFieldAPIKey,
						"api_key",
						"API key",
						cur.apiKey,
						"stored only in the scope .env, never in YAML",
						true,
						func(next string) {
							setDraftState.Update(func(d providerAddDraft) providerAddDraft {
								d.apiKey = next
								d.fieldErrs = nil
								d.rootErr = ""

								return d
							})
						},
					),
				)
			}),
			kx.If(saving, func() kx.Node {
				return term.Box.Style(
					sheet.FieldGroup,
					components.Spinner.Props(components.SpinnerProps{Text: "Creating provider…"}),
				)
			}),
		),
	)
})

type providerAddFormData struct {
	Scope    string `json:"scope"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Endpoint string `json:"endpoint"`
	AuthEnv  string `json:"auth_env"`
	APIKey   string `json:"api_key"`
}

func validateProviderAdd(d providerAddFormData, isCustom bool) map[string]string {
	errs := map[string]string{}
	name := strings.TrimSpace(d.Name)
	provType := strings.TrimSpace(d.Type)
	endpoint := strings.TrimSpace(d.Endpoint)

	if name == "" {
		errs["name"] = "A provider name is required (lowercase slug)."
	} else if !providerAddSlugPattern.MatchString(name) {
		errs["name"] = "Name must use lowercase letters, digits, hyphens, or underscores."
	}

	if provType == "" {
		errs["type"] = "A provider type is required."
	}

	if endpoint != "" && !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		errs["endpoint"] = "Endpoint must start with http:// or https://."
	} else if isCustom && endpoint == "" && provType != "ollama" {
		errs["endpoint"] = "An endpoint URL is required (e.g. https://api.example.com/v1)."
	}

	return errs
}

func providerPresetDescription(p api.ProviderSummary) string {
	var base string

	switch {
	case p.BrowserAuthLabel != "":
		base = p.BrowserAuthLabel + " (browser sign-in)"
	case p.AuthType == "oauth2":
		base = "Browser OAuth sign-in"
	case p.Name == "ollama":
		base = "Local models (" + providerAddOllamaDefault + ")"
	case strings.TrimSpace(p.AuthEnv) != "":
		base = "API key (" + strings.TrimSpace(p.AuthEnv) + ")"
	default:
		base = cmp.Or(strings.TrimSpace(p.AuthType), "API key")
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}

	return ""
}
