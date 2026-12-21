package components

import (
	"unicode/utf8"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type AutocompleteStyles struct {
	Column, Failure style.Style
}

func NewAutocompleteStyles(s *theme.Scheme) AutocompleteStyles {
	common := styles.NewCommon(s)
	return AutocompleteStyles{Column: common.Column.Width(style.Pct(100)), Failure: common.Error}
}

// AutocompleteView renders a source's candidates without changing their order.
type AutocompleteView func(autocomplete.Result, int) kx.Node

// defaultAutocompleteBindings are shown when a consumer does not supply its own.
var defaultAutocompleteBindings = []KeyBinding{
	{Key: "↑/↓", Label: "Navigate"},
	{Key: "Tab", Label: "Select"},
	{Key: "Esc", Label: "Dismiss"},
}

type autocompleteActions struct {
	onSelect func(index int)
	onHover  func(index int)
}

var autocompleteActionsCtx = kx.CreateContext(autocompleteActions{})

// AutocompleteProps presents the state resolved by UseAutocomplete.
type AutocompleteProps struct {
	State    AutocompleteState
	Views    map[string]AutocompleteView
	Bindings []KeyBinding // optional keyboard hint footer; falls back to defaultAutocompleteBindings
	OnSelect func(index int)
	OnHover  func(index int)
}

// Autocomplete renders suggestions without resolving or executing them.
var Autocomplete = kx.FC("Autocomplete", func(props AutocompleteProps) kx.Node {
	sheet := styles.Use(NewAutocompleteStyles)

	state := props.State
	if !state.IsOpen {
		return nil
	}

	if state.Error != nil {
		return ui.Span.Style(
			sheet.Failure,
			kx.Textf("Autocomplete: %v", state.Error),
		)
	}

	if state.IsLoading && len(state.Result.Candidates) == 0 {
		return kx.Text("Completing...")
	}

	var content kx.Node
	actions := autocompleteActions{onSelect: props.OnSelect, onHover: props.OnHover}

	if view := props.Views[state.Result.Source]; view != nil {
		content = autocompleteActionsCtx.Provider(actions, view(state.Result, state.Selected))
	} else {
		options := make([]Option, len(state.Result.Candidates))
		for i, candidate := range state.Result.Candidates {
			label := candidate.Label
			if label == "" {
				label = candidate.Value
			}
			options[i] = Option{
				Value:       candidate.Value,
				Label:       label,
				Description: candidate.Description,
				Cells:       []string{label, candidate.Description},
			}
		}

		var onSelect func(int, Option)

		if props.OnSelect != nil {
			cb := props.OnSelect
			onSelect = func(index int, _ Option) { cb(index) }
		}

		var onHover func(int, Option)

		if props.OnHover != nil {
			cb := props.OnHover
			onHover = func(index int, _ Option) { cb(index) }
		}

		content = OptionList.Props(OptionListProps{
			Options:    options,
			Selected:   state.Selected,
			MaxVisible: DefaultAutocompleteMaxVisible,
			Columns:    AutocompleteDescriptionColumns(options),
			OnSelect:   onSelect,
			OnHover:    onHover,
		})
	}

	// Only surface the keyboard hint when there are candidates to navigate.
	if len(state.Result.Candidates) == 0 {
		return content
	}

	bindings := props.Bindings
	if len(bindings) == 0 {
		bindings = defaultAutocompleteBindings
	}

	return ui.Box.Style(
		sheet.Column,
		content,
		KeyboardHint.Props(KeyboardHintProps{Bindings: bindings}),
	)
})

// AutocompleteDescriptionColumns sizes the fixed label column and leaves the description column flexible.
func AutocompleteDescriptionColumns(options []Option) []Column {
	width := 12

	for _, option := range options {
		label := option.Label
		if label == "" {
			label = option.Value
		}

		needed := utf8.RuneCountInString(label) + 4
		if option.Icon != nil {
			needed += 2
		}
		width = max(width, needed)
	}

	return []Column{
		{
			Width: min(width, 40),
			Clip:  true,
			Style: style.S().Foreground(style.TerminalDefault),
		},
		{},
	}
}
