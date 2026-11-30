package components

import (
	"strings"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// PlanReviewPromptProps defines the properties for the interactive plan review
// prompt opened when exit_plan_mode pauses a turn.
type PlanReviewPromptProps struct {
	Request  api.PlanReviewRequest
	OnSubmit func(api.PlanReviewRequest, api.PlanReviewDecision, func(error))
}

type planReviewOption struct {
	id    string
	label string
}

var planReviewOptions = []planReviewOption{
	{id: string(api.ModeAcceptEdits), label: "Approve & auto-accept edits (accept_edits)"},
	{id: string(api.ModeDefault), label: "Approve with standard prompts (default)"},
	{id: string(api.ModeAuto), label: "Approve autonomous (auto)"},
	{id: "keep_planning", label: "Keep planning"},
}

type planReviewState struct {
	cursor     int
	viewing    bool
	scrollPos  int
	editing    bool
	feedback   string
	submitting bool
	err        string
}

// PlanReviewPrompt renders a compact plan approval prompt for exit_plan_mode,
// with a toggleable scrollable Markdown plan viewer.
func PlanReviewPrompt(props PlanReviewPromptProps) kitex.Node {
	return planReviewPromptFC.Props(props)
}

var planReviewPromptFC = kitex.FC("PlanReviewPrompt", func(props PlanReviewPromptProps) kitex.Node {
	sheet := styles.Use(newPlanReviewStyles)
	state, setState := kitex.UseState(planReviewState{})
	feedbackRef := kitex.UseRef[dom.Element](nil)

	s := state()
	req := props.Request

	trail.UseFocus(feedbackRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  s.editing && !s.submitting,
	})

	submit := func(selectedID, feedback string, canceled bool) {
		if props.OnSubmit == nil || s.submitting {
			return
		}
		next := state()
		next.submitting = true
		next.err = ""
		setState(next)

		var dec api.PlanReviewDecision
		if canceled {
			dec.Canceled = true
		} else {
			switch api.PermissionMode(selectedID) {
			case api.ModeAcceptEdits, api.ModeDefault, api.ModeAuto:
				dec.Approved = true
				dec.Mode = api.PermissionMode(selectedID)
			default:
				dec.Approved = false
				dec.Feedback = strings.TrimSpace(feedback)
			}
		}
		props.OnSubmit(req, dec, func(err error) {
			if err != nil {
				cur := state()
				cur.submitting = false
				cur.err = err.Error()
				setState(cur)
			}
		})
	}

	trail.UseInput(func(input string, k event.KeyEvent) {
		cur := state()
		if cur.submitting || cur.editing || cur.viewing {
			return
		}

		switch {
		case input == "p" || input == "P" || k.MatchString("p"):
			cur.viewing = true
			cur.err = ""
			setState(cur)
		case k.MatchString("esc", "escape"):
			submit("", "", true)
		}
	}, trail.InputOptions{IsActive: !s.submitting && !s.editing && !s.viewing})

	planPath := req.Path
	planContent := req.Content
	hasContent := strings.TrimSpace(planContent) != ""

	header := kitex.Fragment(
		kitex.Span.Style(sheet.title, kitex.Text("Plan review")),
		kitex.If(
			planPath != "",
			func() kitex.Node { return kitex.Span.Style(sheet.path, kitex.Textf(" · %s", planPath)) },
		),
		kitex.If(hasContent, func() kitex.Node {
			lineCount := strings.Count(strings.TrimRight(planContent, "\r\n"), "\n") + 1
			return kitex.Span.Style(sheet.muted, kitex.Textf("  (%d lines)", lineCount))
		}),
	)

	if s.viewing {
		closeViewer := func() {
			cur := state()
			cur.viewing = false
			setState(cur)
		}

		return kitex.Box.Style(sheet.panel, components.ScrollViewer(components.ScrollViewerProps{
			Header:        []kitex.Node{header},
			Markdown:      planContent,
			EmptyText:     "(empty plan file)",
			InitialScroll: s.scrollPos,
			OnScroll: func(pos int) {
				cur := state()
				cur.scrollPos = pos
				setState(cur)
			},
			ViewportStyle: &sheet.viewport,
			Disabled:      s.submitting,
			OnClose:       closeViewer,
			Actions: []components.ScrollViewerAction{
				{Keys: []string{"p", "P", "q", "enter"}, Handler: closeViewer},
			},
			Bindings: []components.KeyBinding{
				{Key: "↑/↓ or j/k", Label: "Scroll"},
				{Key: "pgup/pgdn", Label: "Page"},
				{Key: "g/G", Label: "Top/Bottom"},
				{Key: "p/esc", Label: "Back to review"},
			},
		}))
	}

	menuItems := make([]components.ActionMenuItem, len(planReviewOptions))
	for i, opt := range planReviewOptions {
		item := components.ActionMenuItem{
			ID:    opt.id,
			Label: opt.label,
		}
		if opt.id == "keep_planning" {
			item.Shortcut = "r"
		}
		menuItems[i] = item
	}

	return kitex.Box.Style(sheet.panel,
		kitex.Box.Style(sheet.row, header),
		kitex.Box.Style(sheet.promptRow,
			kitex.Span.Style(sheet.option, kitex.Text("Approve implementation plan?")),
			kitex.Span.Style(sheet.muted, kitex.Text("  (press p to view full plan)")),
		),
		components.ActionMenu(components.ActionMenuProps{
			Items:    menuItems,
			Selected: &s.cursor,
			Numbered: true,
			Disabled: s.editing || s.submitting,
			OnChange: func(index int) {
				cur := state()
				cur.cursor = index
				setState(cur)
			},
			OnSelect: func(_ int, item components.ActionMenuItem) {
				if item.ID == "keep_planning" {
					cur := state()
					cur.editing = true
					cur.err = ""
					setState(cur)

					return
				}
				submit(item.ID, "", false)
			},
		}),
		kitex.If(s.editing, func() kitex.Node {
			return kitex.Box.Style(sheet.feedbackRow,
				kitex.Span.Style(sheet.title, kitex.Text("Feedback (optional): ")),
				kitex.Input(kitex.InputProps{
					Ref:   feedbackRef,
					Value: s.feedback,
					Style: sheet.input,
					OnValueChange: func(val string) {
						cur := state()
						cur.feedback = val
						setState(cur)
					},
					OnKeyDown: func(ke *event.KeyEvent) {
						switch {
						case ke.MatchString("enter"):
							ke.PreventDefault()
							ke.StopPropagation()
							cur := state()
							submit("keep_planning", cur.feedback, false)
						case ke.MatchString("esc", "escape"):
							ke.PreventDefault()
							ke.StopPropagation()
							cur := state()
							cur.editing = false
							setState(cur)
						}
					},
				}),
			)
		}),
		kitex.If(s.submitting, func() kitex.Node {
			return kitex.Box.Style(sheet.status, kitex.Span.Style(sheet.muted, kitex.Text("Submitting…")))
		}),
		kitex.If(s.err != "", func() kitex.Node {
			return kitex.Box.Style(sheet.fullWidth, kitex.Span.Style(sheet.error, kitex.Text(s.err)))
		}),
		kitex.If(!s.submitting, func() kitex.Node {
			var bindings []components.KeyBinding
			if s.editing {
				bindings = []components.KeyBinding{
					{Key: "enter", Label: "Submit"},
					{Key: "esc", Label: "Back"},
				}
			} else {
				bindings = []components.KeyBinding{
					{Key: "↑/↓", Label: "Navigate"},
					{Key: "1-4/enter", Label: "Select"},
					{Key: "p", Label: "View plan"},
					{Key: "r", Label: "Feedback"},
					{Key: "esc", Label: "Cancel"},
				}
			}

			return components.KeyboardHint(components.KeyboardHintProps{Bindings: bindings})
		}),
	)
})

type planReviewStyles struct {
	title, path, muted, option, input, error                        style.Style
	viewport, row, promptRow, feedbackRow, status, fullWidth, panel style.Style
}

func newPlanReviewStyles(s *theme.Scheme) planReviewStyles {
	c := styles.NewCommon(s)
	row := c.Row.Width(style.Percent(100))
	width := style.S().Width(style.Percent(100))
	option := c.Primary.WhiteSpace(style.WhiteSpacePreWrap)
	border := style.SingleBorder().
		Top(true).
		Bottom(true).
		Left(false).
		Right(false).
		Color(s.Color.Border.Default)

	return planReviewStyles{
		title: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary).
			WhiteSpace(style.WhiteSpacePreWrap),
		path: c.Secondary.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		muted:  c.Muted.WhiteSpace(style.WhiteSpacePreWrap),
		option: option,
		input:  option.Flex(1),
		viewport: style.S().
			Border(border).
			Margin(1, 0),
		row:         row,
		promptRow:   row.Margin(1, 0),
		feedbackRow: row.MarginTop(1),
		status:      width.MarginTop(1),
		fullWidth:   width,
		error:       c.Error,
		panel: c.Column.
			Border(style.RoundedBorder().Color(s.Color.Border.Default)).
			Padding(0, 1).
			Width(style.Percent(100)),
	}
}
