package components

import (
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type PlanReviewPromptStyles struct {
	Title, Path, Muted, Option, FeedbackLabel, Error                                 style.Style
	Viewport, Row, PromptRow, FeedbackRow, Status, FullWidth, Panel, PanelSubmitting style.Style
}

func NewPlanReviewPromptStyles(s *theme.Scheme) PlanReviewPromptStyles {
	c := styles.NewCommon(s)
	row := c.Row.Width(style.Pct(100))
	width := style.S().Width(style.Pct(100))
	option := c.Primary.WhiteSpace(style.WhiteSpacePreWrap)
	border := style.SingleBorder().
		Top(true).
		Bottom(true).
		Left(false).
		Right(false).
		Color(s.Color.Border.Default)
	panel := c.Column.
		Display(style.DisplayFlex).
		Padding(0, 1).
		Width(style.Pct(100))

	return PlanReviewPromptStyles{
		Title: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary).
			WhiteSpace(style.WhiteSpacePreWrap),
		Path: c.Secondary.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Muted:  c.Muted.WhiteSpace(style.WhiteSpacePreWrap),
		Option: option,
		FeedbackLabel: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary).
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre),
		Viewport: style.S().
			Border(border).
			Margin(1, 0),
		Row:       row,
		PromptRow: row.Margin(1, 0),
		FeedbackRow: row.
			Display(style.DisplayFlex).
			MinWidth(style.Cells(0)).
			AlignItems(style.AlignStart).
			MarginTop(1),
		Status:          width.MarginTop(1),
		FullWidth:       width,
		Error:           c.Error,
		Panel:           panel.Border(style.RoundedBorder().Color(s.Color.Border.Focus)),
		PanelSubmitting: panel.Border(style.RoundedBorder().Color(s.Color.Border.Default)),
	}
}

// PlanReviewPromptProps defines the properties for the interactive plan review
// prompt opened when exit_plan_mode pauses a turn.
type PlanReviewPromptProps struct {
	Request  api.PlanReviewRequest
	OnSubmit func(api.PlanReviewRequest, api.PlanReviewDecision, func(error))
}

// PlanReviewPrompt renders a compact plan approval prompt for exit_plan_mode,
// with a toggleable scrollable Markdown plan viewer.
var PlanReviewPrompt = kx.FC("PlanReviewPrompt", func(props PlanReviewPromptProps) kx.Node {
	sheet := styles.Use(NewPlanReviewPromptStyles)
	state, setState := kx.UseState(planReviewState{})
	feedbackRef := kx.UseRef[dom.Element](nil)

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

	header := kx.Fragment(
		ui.Span.Style(sheet.Title, kx.Text("Plan review")),
		kx.If(
			planPath != "",
			func() kx.Node { return ui.Span.Style(sheet.Path, kx.Textf(" · %s", planPath)) },
		),
		kx.If(hasContent, func() kx.Node {
			lineCount := strings.Count(strings.TrimRight(planContent, "\r\n"), "\n") + 1
			return ui.Span.Style(sheet.Muted, kx.Textf("  (%d lines)", lineCount))
		}),
	)

	panelStyle := sheet.Panel
	if s.submitting {
		panelStyle = sheet.PanelSubmitting
	}

	if s.viewing {
		closeViewer := func() {
			cur := state()
			cur.viewing = false
			setState(cur)
		}

		return ui.Box.Style(panelStyle, components.ScrollViewer.Props(components.ScrollViewerProps{
			Header:        []kx.Node{header},
			Markdown:      planContent,
			EmptyText:     "(empty plan file)",
			InitialScroll: s.scrollPos,
			OnScroll: func(pos int) {
				cur := state()
				cur.scrollPos = pos
				setState(cur)
			},
			ViewportStyle: &sheet.Viewport,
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

	return ui.Box.Style(panelStyle,
		ui.Box.Style(sheet.Row, header),
		ui.Box.Style(sheet.PromptRow,
			ui.Span.Style(sheet.Option, kx.Text("Approve implementation plan?")),
			ui.Span.Style(sheet.Muted, kx.Text("  (press p to view full plan)")),
		),
		components.ActionMenu.Props(components.ActionMenuProps{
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
		kx.If(s.editing, func() kx.Node {
			return ui.Box.Style(sheet.FeedbackRow,
				ui.Span.Style(sheet.FeedbackLabel, kx.Text("Feedback (optional): ")),
				FeedbackInput.Props(FeedbackInputProps{
					Ref:   feedbackRef,
					Value: s.feedback,
					OnValueChange: func(val string) {
						cur := state()
						cur.feedback = val
						setState(cur)
					},
					OnSubmit: func() {
						submit("keep_planning", state().feedback, false)
					},
					OnCancel: func() {
						cur := state()
						cur.editing = false
						setState(cur)
					},
				}),
			)
		}),
		kx.If(s.submitting, func() kx.Node {
			return ui.Box.Style(sheet.Status, Spinner.Props(SpinnerProps{
				Text:   "Submitting...",
				Status: api.StatusExecuting,
			}))
		}),
		kx.If(s.err != "", func() kx.Node {
			return ui.Box.Style(sheet.FullWidth, ui.Span.Style(sheet.Error, kx.Text(s.err)))
		}),
		kx.If(!s.submitting, func() kx.Node {
			var bindings []components.KeyBinding
			if s.editing {
				bindings = []components.KeyBinding{
					{Key: "enter", Label: "Submit"},
					{Key: "shift+enter", Label: "Newline"},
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

			return components.KeyboardHint.Props(components.KeyboardHintProps{Bindings: bindings})
		}),
	)
})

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
