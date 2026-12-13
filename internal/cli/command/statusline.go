package command

import (
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func (r *Registry) registerStatusLineCommands() {
	r.Register(Command{
		Name:        "statusline",
		Aliases:     []string{"status"},
		Usage:       "/statusline",
		Description: "Configure the REPL status line segments, rows, and compact mode",
		Handler:     r.handleStatusLine,
	})
}

func (r *Registry) handleStatusLine(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf(
			"/statusline does not accept arguments; edit %s directly to configure it non-interactively",
			"statusline.json",
		)
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(StatusLineEditor),
	}))

	return nil
}

type StatusLineEditorStyles struct {
	Column, Title, Warning, Compact style.Style
}

func NewStatusLineEditorStyles(s *theme.Scheme) StatusLineEditorStyles {
	common := styles.NewCommon(s)

	return StatusLineEditorStyles{
		Column:  common.Column.Width(style.Pct(100)),
		Title:   common.Title,
		Warning: common.Warning.OverflowWrap(style.OverflowWrapAnywhere),
		Compact: style.S().Foreground(s.Color.Mode.Plan),
	}
}

// StatusLineEditor renders an interactive status line configuration view
// inside <Slot />. Edits apply live (the rendered status line below previews
// them); s saves to statusline.json, esc discards and restores.
var StatusLineEditor = kx.FC("StatusLineEditor", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	sheet := styles.Use(NewStatusLineEditorStyles)
	st := controller.Use()
	sl := state.StatusLineCtx.Store()

	original := kx.UseRef(sl.Get().Config)
	issues := kx.UseRef(sl.Get().Dropped)
	draft, setDraft := kx.UseState(original.Current)
	all := statusLineEditorSegments(draft().Rows)
	cursor := uicomponents.UseCursor(len(all), 0)

	trail.UseInput(func(_ string, k event.KeyEvent) {
		if cursor.HandleKey(k) {
			return
		}
		id := all[cursor.Index]
		cfg := draft()
		cfg.Rows = slices.Clone(cfg.Rows)
		row, index := statusLineSegmentPosition(cfg.Rows, id)

		switch {
		case k.MatchString("esc", "escape"):
			if _, err := state.ApplyStatusLine(sl, original.Current); err != nil {
				st.AppendError("/statusline", "Failed to restore status line: "+err.Error())
				return
			}
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendCommandOutput("/statusline", "Exited /statusline without saving.")

			return
		case k.MatchString("space", "enter", "t"):
			if row < 0 {
				defaultRow, _ := statusLineSegmentPosition(state.DefaultStatusLineRows, id)
				cfg.Rows[defaultRow] = append(slices.Clone(cfg.Rows[defaultRow]), id)
			} else {
				if len(cfg.Rows[0])+len(cfg.Rows[1]) == 1 {
					return
				}
				cfg.Rows[row] = slices.Delete(slices.Clone(cfg.Rows[row]), index, index+1)
			}
		case k.MatchString("left", "h", "right", "l"):
			if row < 0 {
				return
			}

			target := index + 1
			if k.MatchString("left", "h") {
				target = index - 1
			}

			if target < 0 || target >= len(cfg.Rows[row]) {
				return
			}
			segments := slices.Clone(cfg.Rows[row])
			segments[index], segments[target] = segments[target], segments[index]
			cfg.Rows[row] = segments
		case k.MatchString("r"):
			if row < 0 {
				return
			}
			other := 1 - row
			cfg.Rows[row] = slices.Delete(slices.Clone(cfg.Rows[row]), index, index+1)
			cfg.Rows[other] = append(slices.Clone(cfg.Rows[other]), id)
		case k.MatchString("c"):
			cfg.Compact = !cfg.Compact
		case k.MatchString("s"):
			dropped, err := state.SaveStatusLine(sl, cfg)
			if err != nil {
				st.AppendError("/statusline", "Failed to save statusline.json: "+err.Error())
				return
			}

			msg := "Status line saved to statusline.json."
			if len(dropped) > 0 {
				msg += " Ignored entries: " + strings.Join(dropped, ", ") + "."
			}
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendCommandOutput("/statusline", msg)

			return
		default:
			return
		}

		if _, err := state.ApplyStatusLine(sl, cfg); err != nil {
			st.AppendError("/statusline", "Failed to preview status line: "+err.Error())
			return
		}
		setDraft(cfg)
		cursor.Set(slices.Index(statusLineEditorSegments(cfg.Rows), id))
	})

	options := make([]uicomponents.Option, 0, len(all))
	for _, id := range all {
		i := slices.IndexFunc(statusLineSegmentLabels, func(segment statusLineSegmentLabel) bool {
			return segment.id == id
		})
		options = append(options, uicomponents.Option{
			Value: string(id),
			Cells: []string{string(id), statusLineSegmentLabels[i].description},
		})
	}

	return term.Box.Style(sheet.Column,
		term.Box.Style(sheet.Title, kx.Text("Status line configuration")),
		kx.If(len(issues.Current) > 0, func() kx.Node {
			return term.Box(term.BoxProps{}, term.Span.Style(sheet.Warning,
				kx.Textf("Ignored entries: %s", strings.Join(issues.Current, ", ")),
			))
		}),
		uicomponents.OptionList.Props(uicomponents.OptionListProps{
			Options:  options,
			Selected: cursor.Index,
			Columns:  []uicomponents.Column{{Width: 12}, {}},
			GroupLabel: func(opt uicomponents.Option) string {
				row, _ := statusLineSegmentPosition(draft().Rows, state.StatusLineSegmentID(opt.Value))
				if row < 0 {
					return "Disabled"
				}

				return fmt.Sprintf("Row %d", row+1)
			},
		}),
		term.Box.Style(sheet.Compact,
			kx.Textf("compact: %s (c to toggle)", onOff(draft().Compact)),
		),
		uicomponents.KeyboardHint.Props(uicomponents.KeyboardHintProps{
			Bindings: []uicomponents.KeyBinding{
				{Key: "↑/↓", Label: "Select"},
				{Key: "Space", Label: "Toggle segment"},
				{Key: "←/→", Label: "Reorder in row"},
				{Key: "r", Label: "Move to other row"},
				{Key: "C", Label: "Compact"},
				{Key: "S", Label: "Save"},
				{Key: "Esc", Label: "Discard & exit"},
			},
		}),
	)
})

type statusLineSegmentLabel struct {
	id          state.StatusLineSegmentID
	description string
}

// statusLineSegmentLabels describes every known segment for the editor view.
var statusLineSegmentLabels = []statusLineSegmentLabel{
	{state.StatusLineHint, "shortcut hint / cancel prompt"},
	{state.StatusLineMode, "permission mode badge"},
	{state.StatusLineModel, "active model"},
	{state.StatusLineEffort, "thinking effort"},
	{state.StatusLineWarnings, "status warnings"},
	{state.StatusLineContext, "context window usage"},
	{state.StatusLineCost, "session cost or remaining quota"},
	{state.StatusLineTokens, "session input and output tokens"},
}

func statusLineEditorSegments(rows [][]state.StatusLineSegmentID) []state.StatusLineSegmentID {
	segments := make([]state.StatusLineSegmentID, 0, len(statusLineSegmentLabels))
	for _, row := range rows {
		segments = append(segments, row...)
	}

	for _, segment := range statusLineSegmentLabels {
		if !slices.Contains(segments, segment.id) {
			segments = append(segments, segment.id)
		}
	}

	return segments
}

func statusLineSegmentPosition(rows [][]state.StatusLineSegmentID, id state.StatusLineSegmentID) (row, index int) {
	for r, segments := range rows {
		if i := slices.Index(segments, id); i >= 0 {
			return r, i
		}
	}

	return -1, -1
}

func onOff(v bool) string {
	if v {
		return "on"
	}

	return "off"
}
