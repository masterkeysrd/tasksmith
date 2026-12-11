package command

import (
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
)

type SlotProps struct {
	SlotID string
}

func slotView(c kx.Component[SlotProps]) components.SlotComponent {
	return func(slotID string) kx.Node {
		return c.Props(SlotProps{SlotID: slotID})
	}
}

// CompletionViews returns command-specific completion views for the active mode.
func CompletionViews(activeMode api.PermissionMode) map[string]uicomponents.AutocompleteView {
	return map[string]uicomponents.AutocompleteView{
		"files": func(result autocomplete.Result, selected int) kx.Node {
			options := make([]uicomponents.Option, len(result.Candidates))
			for i, candidate := range result.Candidates {
				file, _ := candidate.Data.(api.WorkspaceFile)

				label := candidate.Label
				if label == "" {
					label = candidate.Value
				}
				options[i] = uicomponents.Option{
					Value:       candidate.Value,
					Label:       label,
					Description: candidate.Description,
					Cells:       []string{label, candidate.Description},
					Icon:        icon.FileIcon.Props(icon.FileIconProps{Path: file.Path, IsDir: file.IsDir}),
				}
			}

			return uicomponents.OptionList.Props(uicomponents.OptionListProps{
				Options:    options,
				Selected:   selected,
				MaxVisible: uicomponents.DefaultAutocompleteMaxVisible,
				Columns:    uicomponents.AutocompleteDescriptionColumns(options),
			})
		},
		"commands:mode": func(result autocomplete.Result, selected int) kx.Node {
			options := make([]uicomponents.Option, len(result.Candidates))
			for i, candidate := range result.Candidates {
				mode, ok := candidate.Data.(api.PermissionMode)

				label := candidate.Label
				if label == "" {
					label = candidate.Value
				}
				options[i] = uicomponents.Option{
					Value:       candidate.Value,
					Label:       label,
					Description: candidate.Description,
					Cells:       []string{label, candidate.Description},
					Current:     ok && mode == activeMode,
				}
			}

			return uicomponents.OptionList.Props(uicomponents.OptionListProps{
				Options:    options,
				Selected:   selected,
				MaxVisible: uicomponents.DefaultAutocompleteMaxVisible,
				Columns:    uicomponents.AutocompleteDescriptionColumns(options),
			})
		},
	}
}
