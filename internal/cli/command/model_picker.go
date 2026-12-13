package command

import (
	"slices"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
)

const (
	modelCurrentMark     = "✓"
	modelDescriptionMax  = 80
	modelPickerCellCount = 5
	modelAliasTableMin   = 80
)

type modelAliasRow struct {
	Alias    string
	Target   string
	Context  string
	Pricing  string
	Assigned bool
}

func modelByID(models []api.Model, id string) (api.Model, bool) {
	for _, model := range models {
		if model.ID == id {
			return model, true
		}
	}

	return api.Model{}, false
}

// modelAliasRows lists the five standard alias tiers with the model each one
// resolves to. Unassigned tiers are kept so the state the F2 editor will show
// is visible before opening it.
func modelAliasRows(assignments []api.AliasAssignment, models []api.Model) []modelAliasRow {
	byAlias := make(map[string]api.AliasAssignment, len(assignments))
	for _, a := range assignments {
		byAlias[a.Alias] = a
	}

	byID := make(map[string]api.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}

	rows := make([]modelAliasRow, 0, len(components.StandardModelAliases))

	for _, std := range components.StandardModelAliases {
		row := modelAliasRow{Alias: "@" + std.Name, Target: "unassigned"}

		if a, ok := byAlias[std.Name]; ok && a.Provider != "" {
			row.Target = a.Provider + "/" + a.Model
			row.Assigned = true

			if m, found := byID[row.Target]; found {
				row.Context = modelContextCell(m)
				if row.Context != "" {
					row.Context += " ctx"
				}

				row.Pricing = modelBillingCell(m)
			}
		}

		rows = append(rows, row)
	}

	return rows
}

func modelAliasOptions(assignments []api.AliasAssignment, models []api.Model) []uicomponents.Option {
	rows := modelAliasRows(assignments, models)
	opts := make([]uicomponents.Option, 0, len(rows))

	for _, row := range rows {
		value := ""
		if row.Assigned {
			value = row.Target
		}

		opts = append(opts, uicomponents.Option{
			Value:       value,
			Label:       row.Alias,
			Description: row.Target,
			Search:      row.Alias + " " + row.Target,
			Cells: []string{
				row.Alias,
				row.Target,
				row.Context,
				"",
				row.Pricing,
			},
		})
	}

	return opts
}

func isModelAliasOption(opt uicomponents.Option) bool {
	return strings.HasPrefix(opt.Label, "@")
}

func modelPickerOptionsForWidth(opts []uicomponents.Option, width int) []uicomponents.Option {
	visible := slices.Clone(opts)
	if width < modelAliasTableMin {
		visible = slices.DeleteFunc(visible, isModelAliasOption)
	}

	return visible
}

// modelEffortLevels returns the discrete effort levels a model declares, or nil
// when it has no effort strategy.
func modelEffortLevels(m api.Model) []string {
	for _, capability := range m.Thinking {
		if capability.Type != "effort" {
			continue
		}

		levels := make([]string, 0, len(capability.Values))
		for _, v := range capability.Values {
			levels = append(levels, v.Value)
		}

		return levels
	}

	return nil
}

// modelEffortDefault returns the effort level a model uses without an override.
func modelEffortDefault(m api.Model) string {
	setting := state.ModelThinkingDefault(&m)
	if setting == nil || setting.Type != "effort" {
		return ""
	}

	return setting.Effort
}

// modelEffortSelected is the effort in force for a model row: the session
// override when the row is the current model, otherwise the model default.
func modelEffortSelected(m api.Model, override string, current bool) string {
	if current && override != "" {
		return override
	}

	return modelEffortDefault(m)
}

// nextModelEffort moves the selected level by delta without wrapping. An
// unknown selection starts from the model default, or the first level.
func nextModelEffort(levels []string, selected string, delta int) string {
	if len(levels) == 0 {
		return ""
	}

	idx := slices.Index(levels, selected)
	if idx < 0 {
		return levels[0]
	}

	return levels[min(max(idx+delta, 0), len(levels)-1)]
}

// modelEffortLine renders the levels with the selected one in brackets.
func modelEffortLine(levels []string, selected, def string) string {
	parts := make([]string, 0, len(levels))

	for _, level := range levels {
		if level == selected {
			level = "[" + level + "]"
		}

		parts = append(parts, level)
	}

	line := "  " + strings.Join(parts, "  ")
	if def != "" {
		line += "   default: " + def
	}

	return line
}

type ModelEffortRowProps struct {
	Model    api.Model
	Override string
	Current  bool
	Width    int
}

// ModelEffortRow shows the effort levels of the highlighted model. Only the
// current model's effort can be changed from the picker.
var ModelEffortRow = kx.FC("ModelEffortRow", func(props ModelEffortRowProps) kx.Node {
	common := styles.UseCommon()
	levels := modelEffortLevels(props.Model)

	if len(levels) == 0 {
		return nil
	}

	title := "  Effort for " + firstNonEmpty(props.Model.Label, props.Model.Name, props.Model.ID)
	if props.Current {
		title += "  ←/→ preview · enter apply"
	}

	selected := modelEffortSelected(props.Model, props.Override, props.Current)
	line := modelEffortLine(levels, selected, modelEffortDefault(props.Model))

	if props.Width > 2 {
		title = format.CompactSingleLine(title, props.Width-2)
		line = format.CompactSingleLine(line, props.Width-2)
	}

	return term.Box.Style(style.S().Margin(1, 0, 0, 0),
		term.Box.Style(common.Row, term.Span.Style(common.Title, kx.Text(title))),
		term.Box.Style(common.Row, term.Span.Style(common.Muted, kx.Text(line))),
	)
})
