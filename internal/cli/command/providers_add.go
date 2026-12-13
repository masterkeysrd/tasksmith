package command

import (
	"context"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/form"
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

type ProvidersAddStyles struct {
	styles.Common
	Control style.Style
	Input   style.Style
}

func NewProvidersAddStyles(s *theme.Scheme) ProvidersAddStyles {
	common := styles.NewCommon(s)
	common.Column = common.Column.Display(style.DisplayFlex).Width(style.Pct(100))
	control := common.Primary.Focus(common.Selected)

	return ProvidersAddStyles{
		Common:  common,
		Control: control,
		Input:   control.Height(style.Cells(1)).Width(style.Pct(100)),
	}
}

type ProvidersAddPaneProps struct {
	Busy      bool
	Client    *client.Client
	OnBack    func()
	OnCreated func(created api.WorkspaceProvider, verdict string)
}

var ProvidersAddPane = kx.FC("ProvidersAddPane", func(props ProvidersAddPaneProps) kx.Node {
	selection, setSelection := kx.UseState[*api.ProviderSummary](nil)
	scope, setScope := kx.UseState("workspace")
	presets := queries.UseProviderPresets(props.Client)

	if preset := selection(); preset != nil {
		props.OnBack = func() { setSelection(nil) }

		return ProviderAddForm.Props(ProviderAddFormProps{
			ProvidersAddPaneProps: props,
			Preset:                *preset,
			Scope:                 scope(),
			OnScope:               setScope,
		})
	}

	if presets.IsLoading {
		return uicomponents.Panel.Props(uicomponents.PanelProps{Title: "Loading provider presets…"})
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
	picker.OnCancel = props.OnBack

	return components.Picker.Props(picker)
})

type ProviderAddFormProps struct {
	ProvidersAddPaneProps
	Preset  api.ProviderSummary
	Scope   string
	OnScope func(string)
}

var ProviderAddForm = kx.FC("ProviderAddForm", func(props ProviderAddFormProps) kx.Node {
	sheet := styles.Use(NewProvidersAddStyles)
	creating, setCreating := kx.UseState(false)
	f := form.Use(form.Options[providerAddFormData]{
		InitialValues: providerAddFormData{
			Scope: props.Scope,
			Name:  props.Preset.Name,
			Type:  props.Preset.Name,
		},
		Mode: form.ValidateOnBlur,
		Validate: func(d providerAddFormData) map[string]string {
			if props.Preset.Name != "" {
				d.Type = props.Preset.Name
			}

			if props.Preset.BrowserAuthLabel != "" {
				d.Name = props.Preset.Name
			}

			return validateProviderAdd(d)
		},
	})
	saving := f.State().IsSubmitting || creating()
	create := queries.UseCreateProvider(props.Client)
	first := kx.UseRef[dom.Element](nil)
	trail.UseFocus(first, trail.FocusOptions{AutoFocus: true, IsActive: true})
	browserOnly := props.Preset.BrowserAuthLabel != ""
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Hint: "tab/shift+tab", Label: "Next/previous field"},
		{Hint: "←/→", Label: "Scope"},
		{Hint: "enter", Label: "Submit"},
		{Keys: []string{"esc", "escape"}, Label: "Back", OnPress: props.OnBack, Disabled: saving},
	}, true)

	submit := f.HandleSubmitAsync(func(ctx context.Context, d providerAddFormData) error {
		defer setCreating(false)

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

		result, err := create(ctx, queries.ProviderCreate{Request: req, BrowserOnly: browserOnly})
		if err != nil {
			return err
		}

		if props.OnCreated != nil && ctx.Err() == nil {
			props.OnCreated(result.Provider, result.Verdict)
		}

		return nil
	})
	onSubmit := func(raw map[string]any) {
		if saving || props.Busy || props.Client == nil {
			return
		}
		setCreating(true)

		if props.Preset.Name != "" {
			raw["type"] = props.Preset.Name
		}

		if browserOnly {
			raw["name"] = props.Preset.Name
		}
		submit(raw)
	}
	submitCurrentValues := func(ke *event.KeyEvent) {
		if !ke.MatchString("enter") || saving || props.Busy || props.Client == nil {
			return
		}
		ke.PreventDefault()
		ke.StopPropagation()

		values := f.State().Values

		values.Scope = props.Scope
		if props.Preset.Name != "" {
			values.Name = props.Preset.Name
			values.Type = props.Preset.Name
		}
		onSubmit(map[string]any{
			"scope":    values.Scope,
			"name":     values.Name,
			"type":     values.Type,
			"endpoint": values.Endpoint,
			"auth_env": values.AuthEnv,
			"api_key":  values.APIKey,
		})
	}
	title := firstNonEmpty(props.Preset.Name, "custom")
	subtitle := ""

	if browserOnly {
		title = components.ProviderDisplayName(props.Preset.Name, props.Preset.DisplayName)
		subtitle = "Fixed browser OAuth preset · sign in via /login " + props.Preset.Name + " after creating"
	}

	rootError := f.State().Errors["root"]
	if rootError != "" {
		rootError = "Failed to create provider: " + rootError
	}

	submitLabel := "Create provider"
	if saving {
		submitLabel = "Loading… Creating provider"
	}

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title:    "Add provider · " + title,
		Error:    rootError,
		Bindings: bindings,
	}, term.Form(term.FormProps{
		Ref:      f.Ref,
		Style:    sheet.Column,
		OnSubmit: onSubmit,
	},
		kx.If(browserOnly, func() kx.Node { return term.Span.Style(sheet.Muted, kx.Text(subtitle)) }),
		kx.Text("Scope"),
		term.RadioGroup(term.RadioGroupProps{
			Value:         props.Scope,
			OnValueChange: props.OnScope,
			Style:         sheet.Column,
			OnKeyDown:     submitCurrentValues,
		},
			term.Radio(term.RadioProps{
				Ref:            first,
				Name:           "scope",
				Value:          "workspace",
				Style:          sheet.Control,
				CheckedGlyph:   "(•) Workspace (.agents/providers)",
				UncheckedGlyph: "( ) Workspace (.agents/providers)",
			}),
			term.Radio(term.RadioProps{
				Name:           "scope",
				Value:          "user",
				Style:          sheet.Control,
				CheckedGlyph:   "(•) User (~/.config/tasksmith/agents/providers)",
				UncheckedGlyph: "( ) User (~/.config/tasksmith/agents/providers)",
			}),
		),
		kx.If(!browserOnly, func() kx.Node {
			return ProviderAddFields.Props(ProviderAddFieldsProps{
				Preset: props.Preset,
				Sheet:  sheet,
				Errs:   f.State().Errors,
			})
		}),
		kx.If(saving, func() kx.Node {
			return term.Span.Style(sheet.Muted, kx.Text("Loading… Creating provider"))
		}),
		uicomponents.Button.Props(uicomponents.ButtonProps{
			Type:     "submit",
			Disabled: saving || props.Busy,
			Variant:  uicomponents.ButtonText,
		}, kx.Text(submitLabel)),
	))
})

type ProviderAddFieldsProps struct {
	Preset api.ProviderSummary
	Sheet  ProvidersAddStyles
	Errs   map[string]string
}

var ProviderAddFields = kx.FC("ProviderAddFields", func(props ProviderAddFieldsProps) kx.Node {
	field := func(name, label, value, hint string) kx.Node {
		return ProviderAddField.Props(ProviderAddFieldProps{
			Name:    name,
			Label:   label,
			Initial: value,
			Hint:    hint,
			Err:     props.Errs[name],
			Sheet:   props.Sheet,
		})
	}

	return kx.Fragment(
		field("name", "Name", props.Preset.Name, "lowercase slug; the manifest file name"),
		kx.If(props.Preset.Name == "", func() kx.Node {
			return field("type", "Type", "", "anthropic, openai, google-genai, ollama, …")
		}),
		field("endpoint", "Endpoint", "", "leave empty to use the preset endpoint"),
		field("auth_env", "Auth env var", props.Preset.AuthEnv, "leave empty to derive <NAME>_API_KEY"),
		field("api_key", "API key", "", "stored only in the scope .env, never in YAML"),
	)
})

type ProviderAddFieldProps struct {
	Name, Label, Initial, Hint, Err string
	Sheet                           ProvidersAddStyles
}

var ProviderAddField = kx.FC("ProviderAddField", func(p ProviderAddFieldProps) kx.Node {
	value, setValue := kx.UseState(p.Initial)
	id := "provider-add-" + p.Name

	return term.Box.Style(p.Sheet.Column,
		term.Label(term.LabelProps{For: id}, kx.Text(p.Label)),
		term.Input(term.InputProps{
			ID:               id,
			Name:             p.Name,
			Password:         p.Name == "api_key",
			Value:            value(),
			OnValueChange:    setValue,
			Placeholder:      p.Hint,
			PlaceholderStyle: p.Sheet.Muted,
			Style:            p.Sheet.Input,
		}),
		kx.If(p.Err != "", func() kx.Node { return term.Span.Style(p.Sheet.Error, kx.Text(p.Err)) }),
	)
})

const customProviderPresetRow = "__custom"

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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}

	return ""
}
