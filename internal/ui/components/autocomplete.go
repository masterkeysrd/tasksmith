package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// AutocompleteView renders a source's candidates without changing their order.
type AutocompleteView func(autocomplete.Result, int) kitex.Node

// defaultAutocompleteBindings are shown when a consumer does not supply its own.
var defaultAutocompleteBindings = []KeyBinding{
	{Key: "↑/↓", Label: "Navigate"},
	{Key: "Tab", Label: "Select"},
	{Key: "Esc", Label: "Dismiss"},
}

// AutocompleteProps presents the state resolved by UseAutocomplete.
type AutocompleteProps struct {
	State    AutocompleteState
	Views    map[string]AutocompleteView
	Bindings []KeyBinding // optional keyboard hint footer; falls back to defaultAutocompleteBindings
}

// Autocomplete renders suggestions without resolving or executing them.
func Autocomplete(props AutocompleteProps) kitex.Node {
	return autocompleteFC.Props(props)
}

type autocompleteStyles struct {
	column, failure style.Style
}

func newAutocompleteStyles(s *theme.Scheme) autocompleteStyles {
	common := styles.NewCommon(s)
	return autocompleteStyles{column: common.Column.Width(style.Percent(100)), failure: common.Error}
}

var autocompleteFC = kitex.FC("Autocomplete", func(props AutocompleteProps) kitex.Node {
	sheet := styles.Use(newAutocompleteStyles)

	state := props.State
	if !state.IsOpen {
		return nil
	}

	if state.Error != nil {
		return kitex.Span.Style(
			sheet.failure,
			kitex.Textf("Autocomplete: %v", state.Error),
		)
	}

	if state.IsLoading && len(state.Result.Candidates) == 0 {
		return kitex.Text("Completing...")
	}

	var content kitex.Node
	if view := props.Views[state.Result.Source]; view != nil {
		content = view(state.Result, state.Selected)
	} else {
		options := make([]Option, len(state.Result.Candidates))
		for i, candidate := range state.Result.Candidates {
			label := candidate.Label
			if label == "" {
				label = candidate.Value
			}
			options[i] = Option{
				Value: candidate.Value, Label: label, Description: candidate.Description,
			}
		}
		content = OptionList(OptionListProps{
			Options: options, Selected: state.Selected, MaxVisible: DefaultAutocompleteMaxVisible,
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

	return kitex.Box.Style(
		sheet.column,
		content,
		KeyboardHint(KeyboardHintProps{Bindings: bindings}),
	)
})
