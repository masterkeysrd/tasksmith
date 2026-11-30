package command

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/form"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type providersAddPaneProps struct {
	busy      bool
	client    *client.Client
	onBack    func()
	onCreated func(created api.WorkspaceProvider, verdict string)
}

const customProviderPresetRow = "__custom"

type providerAddFormProps struct {
	providersAddPaneProps
	preset  api.ProviderSummary
	scope   string
	onScope func(string)
}

var providersAddPane = kitex.FC("ProvidersAddPane", func(props providersAddPaneProps) kitex.Node {
	selection, setSelection := kitex.UseState[*api.ProviderSummary](nil)
	scope, setScope := kitex.UseState("workspace")
	presets := queries.UseProviderPresets(props.client)

	if preset := selection(); preset != nil {
		props.onBack = func() { setSelection(nil) }

		return providerAddForm.Props(providerAddFormProps{
			providersAddPaneProps: props,
			preset:                *preset,
			scope:                 scope(),
			onScope:               setScope,
		})
	}

	if presets.IsLoading {
		return uicomponents.Panel(uicomponents.PanelProps{Title: "Loading provider presets…"})
	}

	options := make([]uicomponents.Option, 0, len(presets.Data)+1)
	for _, p := range presets.Data {
		desc := firstNonEmpty(strings.TrimSpace(p.AuthEnv), p.AuthType)
		if len(p.Models) > 0 {
			desc = strings.TrimSpace(desc + fmt.Sprintf(" · %d models", len(p.Models)))
		}

		options = append(options, uicomponents.Option{
			Value:       p.Name,
			Label:       components.ProviderDisplayName(p.Name, p.DisplayName),
			Description: desc,
			Search:      p.Name + " " + p.AuthEnv,
		})
	}
	options = append(options, uicomponents.Option{
		Value:       customProviderPresetRow,
		Label:       "Custom provider…",
		Description: "Author a ModelProvider manifest for any supported type",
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
	picker.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Continue"},
		{Key: "esc", Label: "Back"},
	}
	picker.OnCancel = props.onBack

	return components.Picker(picker)
})

type providerAddFormData struct {
	Scope    string `json:"scope"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Endpoint string `json:"endpoint"`
	AuthEnv  string `json:"auth_env"`
	APIKey   string `json:"api_key"`
}

func validateProviderAdd(d providerAddFormData) map[string]string {
	errs := map[string]string{}
	if strings.TrimSpace(d.Name) == "" {
		errs["name"] = "A provider name is required (lowercase slug)."
	}

	if strings.TrimSpace(d.Type) == "" {
		errs["type"] = "A provider type is required."
	}

	return errs
}

type providersAddStyles struct {
	styles.Common
	Control   style.Style
	Input     style.Style
	Concealed style.Style
}

func newProvidersAddStyles(s *theme.Scheme) providersAddStyles {
	common := styles.NewCommon(s)
	common.Column = common.Column.Display(style.DisplayFlex).Width(style.Percent(100))
	common.Row = common.Row.Display(style.DisplayFlex).Width(style.Percent(100)).Height(style.Cells(1))
	control := common.Primary.Focus(common.Selected)

	return providersAddStyles{
		Common:    common,
		Control:   control,
		Input:     control.Height(style.Cells(1)).Width(style.Percent(100)),
		Concealed: style.S().Width(style.Cells(0)).MaxWidth(style.Cells(0)).Overflow(style.OverflowHidden),
	}
}

var providerAddForm = kitex.FC("ProviderAddForm", func(props providerAddFormProps) kitex.Node {
	sheet := styles.Use(newProvidersAddStyles)
	f := form.Use(form.Options[providerAddFormData]{Validate: validateProviderAdd})
	saving, setSaving := kitex.UseState(false)
	create := queries.UseCreateProvider(props.client)
	first := kitex.UseRef[dom.Element](nil)
	trail.UseFocus(first, trail.FocusOptions{AutoFocus: true, IsActive: true})
	browserOnly := props.preset.BrowserAuthLabel != ""
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Hint: "tab/shift+tab", Label: "Next/previous field"},
		{Hint: "←/→", Label: "Scope"},
		{Hint: "enter", Label: "Submit"},
		{Keys: []string{"esc", "escape"}, Label: "Back", OnPress: props.onBack, Disabled: saving()},
	}, true)

	submit := f.HandleSubmit(func(d providerAddFormData) error {
		setSaving(true)

		req := api.CreateProviderRequest{
			Scope: d.Scope,
			Name:  strings.TrimSpace(d.Name),
			Type:  strings.TrimSpace(d.Type),
		}
		if !browserOnly {
			req.Endpoint = strings.TrimSpace(d.Endpoint)
			req.AuthEnv = strings.ToUpper(strings.TrimSpace(d.AuthEnv))
			req.APIKey = strings.TrimSpace(d.APIKey)
		}
		action := queries.ProviderCreate{Request: req, BrowserOnly: browserOnly}
		create(action, func(result queries.CreatedProvider, err error) {
			setSaving(false)

			if err != nil {
				f.SetError("root", "Failed to create provider: "+err.Error())
				return
			}

			if props.onCreated != nil {
				props.onCreated(result.Provider, result.Verdict)
			}
		})

		return nil
	})
	onSubmit := func(raw map[string]any) {
		if saving() || props.busy || props.client == nil {
			return
		}

		if props.preset.Name != "" {
			raw["type"] = props.preset.Name
		}

		if browserOnly {
			raw["name"] = props.preset.Name
		}
		submit(raw)
	}
	title := firstNonEmpty(props.preset.Name, "custom")
	subtitle := ""

	if browserOnly {
		title = components.ProviderDisplayName(props.preset.Name, props.preset.DisplayName)
		subtitle = "Fixed browser OAuth preset · sign in via /login " + props.preset.Name + " after creating"
	}

	return uicomponents.Panel(uicomponents.PanelProps{
		Title:    "Add provider · " + title,
		Error:    f.State().Errors["root"],
		Bindings: bindings,
	}, kitex.Form(kitex.FormProps{Style: sheet.Column, OnSubmit: onSubmit},
		kitex.If(browserOnly, func() kitex.Node { return kitex.Span.Style(sheet.Muted, kitex.Text(subtitle)) }),
		kitex.Text("Scope"),
		kitex.RadioGroup(kitex.RadioGroupProps{Value: props.scope, OnValueChange: props.onScope, Style: sheet.Column},
			kitex.Radio(kitex.RadioProps{
				Ref:            first,
				Name:           "scope",
				Value:          "workspace",
				Style:          sheet.Control,
				CheckedGlyph:   "(•) Workspace (.agents/providers)",
				UncheckedGlyph: "( ) Workspace (.agents/providers)",
			}),
			kitex.Radio(kitex.RadioProps{
				Name:           "scope",
				Value:          "user",
				Style:          sheet.Control,
				CheckedGlyph:   "(•) User (~/.config/tasksmith/agents/providers)",
				UncheckedGlyph: "( ) User (~/.config/tasksmith/agents/providers)",
			}),
		),
		kitex.If(!browserOnly, func() kitex.Node { return providerAddFields(props.preset, sheet, f.State().Errors) }),
		uicomponents.Button(uicomponents.ButtonProps{
			Type:     "submit",
			Disabled: saving() || props.busy,
			Variant:  uicomponents.ButtonText,
		}, kitex.Text("Create provider")),
	))
})

func providerAddFields(preset api.ProviderSummary, sheet providersAddStyles, errs map[string]string) kitex.Node {
	field := func(name, label, value, hint string) kitex.Node {
		return providerAddField.Props(providerAddFieldProps{
			name:    name,
			label:   label,
			initial: value,
			hint:    hint,
			err:     errs[name],
			sheet:   sheet,
		})
	}

	return kitex.Fragment(
		field("name", "Name", preset.Name, "lowercase slug; the manifest file name"),
		kitex.If(preset.Name == "", func() kitex.Node {
			return field("type", "Type", "", "anthropic, openai, google-genai, ollama, …")
		}),
		field("endpoint", "Endpoint", "", "leave empty to use the preset endpoint"),
		field("auth_env", "Auth env var", preset.AuthEnv, "leave empty to derive <NAME>_API_KEY"),
		field("api_key", "API key", "", "stored only in the scope .env, never in YAML"),
	)
}

type providerAddFieldProps struct {
	name, label, initial, hint, err string
	sheet                           providersAddStyles
}

var providerAddField = kitex.FC("ProviderAddField", func(p providerAddFieldProps) kitex.Node {
	value, setValue := kitex.UseState(p.initial)
	ref := kitex.UseRef[dom.Element](nil)
	focused := kitex.UseFocus(ref)
	masked := p.name == "api_key" && value() != ""
	rowStyle := p.sheet.Row.When(masked && focused, p.sheet.Selected)
	input := kitex.Input(kitex.InputProps{
		Name:             p.name,
		Ref:              ref,
		Value:            value(),
		OnValueChange:    setValue,
		Placeholder:      p.hint,
		PlaceholderStyle: p.sheet.Muted,
		Style:            p.sheet.Input.When(masked, p.sheet.Concealed),
	})

	return kitex.Box.Style(p.sheet.Column,
		kitex.Text(p.label),
		kitex.Box(kitex.BoxProps{
			Style: rowStyle,
			OnClick: func(*event.MouseEvent) {
				if masked && ref.Current != nil {
					ref.Current.Focus()
				}
			},
		}, input, kitex.If(masked, func() kitex.Node {
			return kitex.Span(kitex.SpanProps{},
				kitex.Text(strings.Repeat("•", min(len(value()), 24))),
			)
		})),
		kitex.If(p.err != "", func() kitex.Node { return kitex.Span.Style(p.sheet.Error, kitex.Text(p.err)) }),
	)
})

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}

	return ""
}
