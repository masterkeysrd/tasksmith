package components

import (
	"cmp"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type QuestionPromptStyles struct {
	HeaderTitle, HeaderDesc, Question, Description                  style.Style
	Option, FocusedOption, Recommended                              style.Style
	Cursor, SelectedMark, MutedMark                                 style.Style
	Input, InputLabel, Placeholder                                  style.Style
	ActiveTab, DoneTabIcon, InactiveTab, TabSep                     style.Style
	Width, Row, RowHover, TabRow, OptionDescRow, OptionDesc, Footer style.Style
	ReviewRow, ReviewLabel, ReviewValue, ReviewFocused              style.Style
	Error, Panel, PanelSubmitting                                   style.Style
}

func NewQuestionPromptStyles(s *theme.Scheme) QuestionPromptStyles {
	c := styles.NewCommon(s)
	wrappedPrimary := c.Primary.
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)
	wrappedSecondary := c.Secondary.
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)
	wrappedMuted := c.Muted.
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)
	accent := style.S().
		Bold(true).
		Foreground(s.Color.Icon.Primary)
	fixed := style.S().
		Flex(0, 0).
		WhiteSpace(style.WhiteSpacePre)
	row := c.Row.
		Display(style.DisplayFlex).
		Width(style.Pct(100)).
		MinWidth(style.Cells(0))

	return QuestionPromptStyles{
		HeaderTitle:   wrappedPrimary.Bold(true),
		HeaderDesc:    wrappedMuted,
		Question:      accent.WhiteSpace(style.WhiteSpacePreWrap),
		Description:   wrappedSecondary,
		Option:        wrappedPrimary,
		FocusedOption: wrappedPrimary.Bold(true),
		Recommended:   fixed.Foreground(s.Color.Text.Success),
		Cursor:        fixed.Bold(true).Foreground(s.Color.Icon.Primary),
		SelectedMark:  fixed.Foreground(s.Color.Text.Success),
		MutedMark:     fixed.Foreground(s.Color.Text.Muted),
		Input: wrappedPrimary.
			Bold(true).
			Flex(1, 1).
			MinWidth(style.Cells(0)),
		InputLabel:    fixed.Bold(true).Foreground(s.Color.Text.Primary),
		Placeholder:   c.Muted,
		ActiveTab:     accent.WhiteSpace(style.WhiteSpacePre),
		DoneTabIcon:   fixed.Foreground(s.Color.Text.Success),
		InactiveTab:   c.Secondary.WhiteSpace(style.WhiteSpacePre),
		TabSep:        c.Muted.WhiteSpace(style.WhiteSpacePre),
		Width:         style.S().Width(style.Pct(100)),
		Row:           row,
		RowHover:      style.S().Background(styles.HoverBackground(s)),
		TabRow:        row.MarginTop(1),
		OptionDescRow: style.S().Width(style.Pct(100)).Padding(0, 0, 0, 4),
		OptionDesc:    wrappedMuted,
		Footer:        style.S().Width(style.Pct(100)).MarginTop(1),
		ReviewRow:     row,
		ReviewLabel:   fixed.Foreground(s.Color.Text.Secondary),
		ReviewValue:   wrappedPrimary.Flex(1, 1).MinWidth(style.Cells(0)),
		ReviewFocused: wrappedPrimary.Bold(true).Flex(1, 1).MinWidth(style.Cells(0)),
		Error:         c.Error.WhiteSpace(style.WhiteSpacePreWrap),
		Panel: c.Column.
			Display(style.DisplayFlex).
			Border(style.RoundedBorder().Color(s.Color.Border.Focus)).
			Padding(1, 2).
			Width(style.Pct(100)),
		PanelSubmitting: c.Column.
			Display(style.DisplayFlex).
			Border(style.RoundedBorder().Color(s.Color.Border.Default)).
			Padding(1, 2).
			Width(style.Pct(100)),
	}
}

type QuestionPromptProps struct {
	Request  api.QuestionRequest
	OnSubmit func(api.QuestionRequest, api.QuestionResponse, func(error))
}

var QuestionPrompt = kx.FC("QuestionPrompt", func(props QuestionPromptProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)
	mode := icon.UseMode()
	form, setForm := kx.UseStateFunc(func() questionForm {
		return newQuestionForm(props.Request)
	})
	inputRef := kx.UseRef[dom.Element](nil)
	f := form()
	req := props.Request
	inputActive := f.editing && !f.canceling && !f.submitting
	trail.UseFocus(inputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  inputActive,
	})
	kx.UseEffect(func() {
		if inputActive && inputRef.Current != nil {
			inputRef.Current.Focus()
		}
	}, inputActive, f.step)

	if len(req.Questions) == 0 {
		return nil
	}

	update := func(next questionForm) { setForm(next) }
	clone := func() questionForm {
		n := form()
		n.answers = slices.Clone(n.answers)
		n.answered = slices.Clone(n.answered)

		return n
	}
	move := func(n *questionForm, step int) {
		n.step, n.cursor, n.err = step, 0, ""

		if step == len(req.Questions) {
			n.cursor = len(req.Questions)
			n.editing = false

			return
		}

		n.editing = step < len(req.Questions) && req.Questions[step].Type == string(api.QuestionTypeText)
		if step < len(req.Questions) {
			q := req.Questions[step]

			a := n.answers[step]
			if q.Type == string(api.QuestionTypeSingle) {
				if a.Text != "" {
					n.cursor = len(q.Options)
				} else if len(a.Selected) > 0 {
					for i, option := range q.Options {
						if option.ID == a.Selected[0] {
							n.cursor = i
							break
						}
					}
				}
			} else if q.Type == string(api.QuestionTypeConfirm) && a.Confirmed != nil && !*a.Confirmed {
				n.cursor = 1
			}
		}

		if n.editing {
			n.input = n.answers[step].Text
		}
	}
	submit := func(n questionForm, canceled bool) {
		if props.OnSubmit == nil || n.submitting {
			return
		}
		n.submitting, n.err = true, ""
		update(n)

		response := api.QuestionResponse{Canceled: canceled}
		if !canceled {
			response.Answers = slices.Clone(n.answers)
		}
		props.OnSubmit(req, response, func(err error) {
			if err != nil {
				current := form()

				current.submitting, current.canceling, current.err = false, false, err.Error()
				if current.step < len(req.Questions) &&
					req.Questions[current.step].Type == string(api.QuestionTypeText) {
					current.editing = true
				}
				update(current)
			}
		})
	}
	advance := func(n questionForm) {
		n.answered[n.step] = true
		if len(req.Questions) == 1 {
			submit(n, false)
			return
		}

		for i := range n.answered {
			if !n.answered[i] {
				move(&n, i)
				update(n)

				return
			}
		}
		move(&n, len(req.Questions))
		update(n)
	}
	commitInput := func() {
		n := clone()
		if strings.TrimSpace(n.input) == "" {
			if req.Questions[n.step].Type == string(api.QuestionTypeMulti) {
				n.answers[n.step].Text = ""
				n.editing, n.err = false, ""
				n.cursor = 0
				update(n)

				return
			}
			n.err = "Enter an answer."
			update(n)

			return
		}
		q := req.Questions[n.step]

		n.answers[n.step].Text = strings.TrimSpace(n.input)
		if q.Type == string(api.QuestionTypeSingle) {
			n.answers[n.step].Selected = nil
		}

		n.editing = false
		if q.Type == string(api.QuestionTypeMulti) {
			n.err = ""
			n.cursor = 0
			update(n)
		} else {
			advance(n)
		}
	}

	trail.UseInput(func(input string, k event.KeyEvent) {
		n := clone()
		if n.submitting || n.editing && !n.canceling {
			return
		}

		if n.canceling {
			switch {
			case k.MatchString("esc", "escape", "n"):
				n.canceling = false
				update(n)
			case k.MatchString("y", "enter"):
				submit(n, true)
			}

			return
		}

		if k.MatchString("esc", "escape") {
			n.canceling = true
			update(n)

			return
		}

		if k.MatchString("left", "shift+tab") && n.step > 0 {
			move(&n, n.step-1)
			update(n)

			return
		}

		if k.MatchString("right", "tab") && n.step < len(req.Questions) && len(req.Questions) > 1 {
			if n.answered[n.step] {
				move(&n, n.step+1)
			} else {
				n.err = "Answer this question before continuing."
			}
			update(n)

			return
		}

		if n.step == len(req.Questions) {
			if next, ok := components.StepCursor(n.cursor, len(req.Questions)+1, k); ok {
				n.cursor = next
				update(n)

				return
			}

			if k.MatchString("enter") {
				if n.cursor >= 0 && n.cursor < len(req.Questions) {
					move(&n, n.cursor)
					update(n)

					return
				}

				for i, answered := range n.answered {
					if !answered {
						move(&n, i)
						n.err = "Answer this question before submitting."
						update(n)

						return
					}
				}
				submit(n, false)
			}

			return
		}
		q := req.Questions[n.step]

		rows := len(q.Options) + 1
		if q.Type == string(api.QuestionTypeConfirm) {
			rows = 2
		}

		if next, ok := components.StepCursor(n.cursor, rows, k); ok {
			n.cursor = next
			update(n)

			return
		}

		switch {
		case q.Type == string(api.QuestionTypeMulti) && (input == " " || k.MatchString("space")):
			if n.cursor == len(q.Options) {
				n.editing, n.input = true, n.answers[n.step].Text
			} else {
				id := q.Options[n.cursor].ID

				selected := slices.Clone(n.answers[n.step].Selected)
				if slices.Contains(selected, id) {
					selected = slices.DeleteFunc(selected, func(s string) bool { return s == id })
				} else {
					selected = append(selected, id)
				}
				n.answers[n.step].Selected = selected
			}
			n.err = ""
			update(n)
		case k.MatchString("enter"):
			if q.Type == string(api.QuestionTypeConfirm) {
				n.answers[n.step].Confirmed = new(n.cursor == 0)
				advance(n)
			} else if q.Type == string(api.QuestionTypeSingle) {
				if n.cursor == len(q.Options) {
					n.editing, n.input = true, n.answers[n.step].Text
					update(n)
				} else {
					n.answers[n.step].Selected = []string{q.Options[n.cursor].ID}
					n.answers[n.step].Text = ""
					advance(n)
				}
			} else if q.Type == string(api.QuestionTypeMulti) {
				if n.cursor == len(q.Options) {
					n.editing, n.input = true, n.answers[n.step].Text
					update(n)
				} else if len(n.answers[n.step].Selected) == 0 && strings.TrimSpace(n.answers[n.step].Text) == "" {
					n.err = "Select at least one option or enter a custom answer."
					update(n)
				} else {
					advance(n)
				}
			}
		}
	})

	handleInputChange := func(val string) {
		n := form()
		n.input = val
		setForm(n)
	}

	handleInputKeyDown := func(q api.Question) func(*event.KeyEvent) {
		return func(ke *event.KeyEvent) {
			switch {
			case ke.MatchString("enter"):
				ke.PreventDefault()
				ke.StopPropagation()
				commitInput()
			case ke.MatchString("tab") &&
				!ke.MatchString("shift+tab") &&
				q.Type == string(api.QuestionTypeText) &&
				len(req.Questions) > 1:
				ke.PreventDefault()
				ke.StopPropagation()

				n := clone()
				if strings.TrimSpace(n.input) == "" {
					n.err = "Enter an answer."
				} else {
					n.answers[n.step].Text = strings.TrimSpace(n.input)
					n.answered[n.step] = true
					move(&n, n.step+1)

					if n.step == len(req.Questions) {
						for i, answered := range n.answered {
							if !answered {
								move(&n, i)
								n.err = "Answer this question before continuing."

								break
							}
						}
					}
				}
				setForm(n)
			case ke.MatchString("shift+tab") &&
				q.Type == string(api.QuestionTypeText) &&
				f.step > 0:
				ke.PreventDefault()
				ke.StopPropagation()
				n := clone()
				n.answers[n.step].Text = n.input
				move(&n, n.step-1)
				setForm(n)
			case ke.MatchString("esc", "escape"):
				ke.PreventDefault()
				ke.StopPropagation()

				n := form()
				if q.Type == string(api.QuestionTypeText) {
					n.canceling = true
				} else {
					n.editing = false
				}
				setForm(n)
			}
		}
	}

	review := f.step == len(req.Questions)

	onTabSelect := func(step int) {
		if f.submitting || f.canceling || step == f.step || step < 0 || step > len(req.Questions) {
			return
		}

		n := clone()
		if n.step < len(req.Questions) && req.Questions[n.step].Type == string(api.QuestionTypeText) {
			n.answers[n.step].Text = n.input
		}
		move(&n, step)
		update(n)
	}

	onReviewHover := func(idx int) {
		if f.submitting || f.canceling || f.cursor == idx {
			return
		}
		n := clone()
		n.cursor = idx
		update(n)
	}

	onReviewSelect := func(idx int) {
		if f.submitting || f.canceling {
			return
		}
		n := clone()
		n.cursor = idx

		if idx >= 0 && idx < len(req.Questions) {
			move(&n, idx)
			update(n)

			return
		}

		for i, answered := range n.answered {
			if !answered {
				move(&n, i)
				n.err = "Answer this question before submitting."
				update(n)

				return
			}
		}
		submit(n, false)
	}

	onOptionHover := func(idx int) {
		if f.submitting || f.canceling || f.editing || f.cursor == idx {
			return
		}
		n := clone()
		n.cursor = idx
		update(n)
	}

	onOptionSelect := func(idx int) {
		if f.submitting || f.canceling || f.step >= len(req.Questions) {
			return
		}
		q := req.Questions[f.step]
		n := clone()
		n.cursor = idx
		n.err = ""

		switch api.QuestionType(q.Type) {
		case api.QuestionTypeConfirm:
			n.answers[n.step].Confirmed = new(idx == 0)
			advance(n)
		case api.QuestionTypeSingle:
			if idx == len(q.Options) {
				n.editing, n.input = true, n.answers[n.step].Text
				update(n)
			} else if idx >= 0 && idx < len(q.Options) {
				n.answers[n.step].Selected = []string{q.Options[idx].ID}
				n.answers[n.step].Text = ""
				advance(n)
			}
		case api.QuestionTypeMulti:
			if idx == len(q.Options) {
				n.editing, n.input = true, n.answers[n.step].Text
			} else if idx >= 0 && idx < len(q.Options) {
				id := q.Options[idx].ID
				selected := slices.Clone(n.answers[n.step].Selected)

				if slices.Contains(selected, id) {
					selected = slices.DeleteFunc(selected, func(s string) bool { return s == id })
				} else {
					selected = append(selected, id)
				}
				n.answers[n.step].Selected = selected
			}
			update(n)
		}
	}

	var content kx.Node
	if review {
		content = QuestionReview.Props(QuestionReviewProps{
			Questions:  req.Questions,
			Answers:    f.answers,
			Cursor:     f.cursor,
			Mode:       mode,
			Submitting: f.submitting,
			OnHover:    onReviewHover,
			OnSelect:   onReviewSelect,
		})
	} else {
		q := req.Questions[f.step]
		isTextQuestion := q.Type == string(api.QuestionTypeText)

		content = kx.Fragment(
			questionLine(sheet.Width, sheet.Question, q.Question),
			questionLine(sheet.Width, sheet.Description, q.Description),
			trail.Newline(1),
			QuestionOptions.Props(QuestionOptionsProps{
				Question:      q,
				Form:          f,
				Mode:          mode,
				InputRef:      inputRef,
				OnInputChange: handleInputChange,
				OnInputKey:    handleInputKeyDown(q),
				OnHover:       onOptionHover,
				OnSelect:      onOptionSelect,
			}),
			kx.If(isTextQuestion && f.editing && !f.canceling, func() kx.Node {
				return ui.Box.Style(sheet.Row,
					ui.Span.Style(sheet.Cursor, kx.Text("❯ ")),
					ui.Input(ui.InputProps{
						Ref:              inputRef,
						Value:            f.input,
						Placeholder:      "Type your answer…",
						PlaceholderStyle: sheet.Placeholder,
						Disabled:         f.submitting,
						Style:            sheet.Input,
						OnValueChange:    handleInputChange,
						OnKeyDown:        handleInputKeyDown(q),
					}),
				)
			}),
		)
	}

	panelStyle := sheet.Panel
	if f.submitting {
		panelStyle = sheet.PanelSubmitting
	}

	return ui.Box.Style(
		panelStyle,
		questionLine(sheet.Width, sheet.HeaderTitle, cmp.Or(req.Title, "Question")),
		kx.If(
			req.Description != "",
			func() kx.Node { return questionLine(sheet.Width, sheet.HeaderDesc, req.Description) },
		),
		QuestionTabs.Props(QuestionTabsProps{
			Questions: req.Questions,
			Answered:  f.answered,
			Step:      f.step,
			Mode:      mode,
			OnSelect:  onTabSelect,
		}),
		trail.Newline(1),
		content,
		kx.If(f.canceling, func() kx.Node {
			return ui.Box.Style(
				sheet.Footer,
				ui.Span.Style(sheet.Question, kx.Text("Cancel this question? y/enter: yes  n/esc: no")),
			)
		}),
		kx.If(f.submitting, func() kx.Node {
			return ui.Box.Style(
				sheet.Footer,
				Spinner.Props(SpinnerProps{
					Text:   "Submitting...",
					Status: api.StatusExecuting,
				}),
			)
		}),
		kx.If(f.err != "", func() kx.Node {
			return ui.Box.Style(
				sheet.Footer,
				ui.Span.Style(sheet.Error, kx.Text(f.err)),
			)
		}),
		kx.If(!f.submitting && !f.canceling, func() kx.Node {
			return ui.Box.Style(
				sheet.Footer,
				components.KeyboardHint.Props(components.KeyboardHintProps{
					Bindings: questionBindings(req, f),
				}),
			)
		}),
	)
})

type QuestionTabsProps struct {
	Questions []api.Question
	Answered  []bool
	Step      int
	Mode      icon.Mode
	OnSelect  func(step int)
}

var QuestionTabs = kx.FC("QuestionTabs", func(props QuestionTabsProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)

	if len(props.Questions) < 2 {
		return nil
	}

	tab := func(label string, index int) kx.Node {
		isActive := index == props.Step
		isDone := !isActive && index < len(props.Answered) && props.Answered[index]

		glyph := icon.CircleOutlineGlyph.For(props.Mode)
		glyphStyle := sheet.InactiveTab
		labelStyle := sheet.InactiveTab

		switch {
		case isActive:
			glyph = icon.CircleFilledGlyph.For(props.Mode)
			glyphStyle = sheet.ActiveTab
			labelStyle = sheet.ActiveTab
		case isDone:
			glyph = icon.CheckGlyph.For(props.Mode)
			glyphStyle = sheet.DoneTabIcon
		}

		tabProps := ui.BoxProps{
			Style: style.S().Display(style.DisplayFlex).FlexDirection(style.FlexRow).Hover(sheet.RowHover),
		}

		if props.OnSelect != nil {
			idx := index
			tabProps.OnClick = func(ev *event.MouseEvent) {
				if ev.Button == event.ButtonLeft {
					props.OnSelect(idx)
				}
			}
		}

		return kx.Fragment(
			kx.If(index > 0, func() kx.Node { return ui.Span.Style(sheet.TabSep, kx.Text(" · ")) }),
			ui.Box(tabProps,
				ui.Span.Style(glyphStyle, kx.Text(glyph+" ")),
				ui.Span.Style(labelStyle, kx.Text(label)),
			),
		)
	}

	return ui.Box.Style(
		sheet.TabRow,
		kx.Map(props.Questions, func(q api.Question, i int) kx.Node {
			return tab(questionLabel(q), i)
		}),
		tab("Review", len(props.Questions)),
	)
})

type QuestionReviewProps struct {
	Questions  []api.Question
	Answers    []api.QuestionAnswer
	Cursor     int
	Mode       icon.Mode
	Submitting bool
	OnHover    func(index int)
	OnSelect   func(index int)
}

var QuestionReview = kx.FC("QuestionReview", func(props QuestionReviewProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)

	labels := make([]string, len(props.Questions))
	maxLabel := 0

	for i, q := range props.Questions {
		label := questionLabel(q) + ":"
		labels[i] = label

		if n := len([]rune(label)); n > maxLabel {
			maxLabel = n
		}
	}

	submitFocused := props.Cursor == len(props.Questions)
	submitMark := icon.CheckGlyph.For(props.Mode)

	return kx.Fragment(
		questionLine(sheet.Width, sheet.Question, "Review your answers"),
		trail.Newline(1),
		kx.Map(props.Questions, func(q api.Question, i int) kx.Node {
			isFocused := !props.Submitting && i == props.Cursor
			answerText := questionAnswerText(q, props.Answers[i])
			paddedLabel := labels[i] + strings.Repeat(" ", max(1, maxLabel-len([]rune(labels[i]))+2))

			rowStyle := sheet.ReviewRow
			if len([]rune(answerText)) > 60 || strings.Contains(answerText, "\n") {
				rowStyle = rowStyle.MarginBottom(1)
			}

			cursorNode := ui.Span.Style(sheet.MutedMark, kx.Text("  "))

			valueStyle := sheet.ReviewValue
			if isFocused {
				cursorNode = ui.Span.Style(sheet.Cursor, kx.Text("❯ "))
				valueStyle = sheet.ReviewFocused
			}

			reviewProps := ui.BoxProps{Style: rowStyle}

			if !props.Submitting {
				idx := i
				reviewProps.Style = rowStyle.Hover(sheet.RowHover)
				reviewProps.OnMouseEnter = func(*event.MouseEvent) {
					if props.OnHover != nil {
						props.OnHover(idx)
					}
				}
				reviewProps.OnClick = func(ev *event.MouseEvent) {
					if ev.Button == event.ButtonLeft && props.OnSelect != nil {
						props.OnSelect(idx)
					}
				}
			}

			return ui.Box(
				reviewProps,
				cursorNode,
				ui.Span.Style(sheet.ReviewLabel, kx.Text(paddedLabel)),
				ui.Span.Style(valueStyle, kx.Text(answerText)),
			)
		}),
		kx.If(!props.Submitting, func() kx.Node {
			cursorNode := ui.Span.Style(sheet.MutedMark, kx.Text("  "))
			markStyle := sheet.MutedMark
			labelStyle := sheet.Option

			if submitFocused {
				cursorNode = ui.Span.Style(sheet.Cursor, kx.Text("❯ "))
				markStyle = sheet.SelectedMark
				labelStyle = sheet.FocusedOption
			}

			submitIdx := len(props.Questions)
			submitProps := ui.BoxProps{
				Style: sheet.Row.Hover(sheet.RowHover),
				OnMouseEnter: func(*event.MouseEvent) {
					if props.OnHover != nil {
						props.OnHover(submitIdx)
					}
				},
				OnClick: func(ev *event.MouseEvent) {
					if ev.Button == event.ButtonLeft && props.OnSelect != nil {
						props.OnSelect(submitIdx)
					}
				},
			}

			return kx.Fragment(
				trail.Newline(1),
				ui.Box(
					submitProps,
					cursorNode,
					ui.Span.Style(markStyle, kx.Text(submitMark+" ")),
					ui.Span.Style(labelStyle, kx.Text("Submit answers")),
				),
			)
		}),
	)
})

type QuestionOptionsProps struct {
	Question      api.Question
	Form          questionForm
	Mode          icon.Mode
	InputRef      kx.Ref[dom.Element]
	OnInputChange func(string)
	OnInputKey    func(*event.KeyEvent)
	OnHover       func(index int)
	OnSelect      func(index int)
}

var QuestionOptions = kx.FC("QuestionOptions", func(props QuestionOptionsProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)

	switch api.QuestionType(props.Question.Type) {
	case api.QuestionTypeSingle, api.QuestionTypeMulti, api.QuestionTypeConfirm:
	default:
		return nil
	}

	options := props.Question.Options
	hasOther := props.Question.Type != string(api.QuestionTypeConfirm)

	if !hasOther {
		options = []api.QuestionOption{{Label: "Yes"}, {Label: "No"}}
	} else {
		options = append(slices.Clone(options), api.QuestionOption{Label: "Other — type an answer"})
	}

	isMulti := props.Question.Type == string(api.QuestionTypeMulti)
	ans := props.Form.answers[props.Form.step]

	return kx.Map(options, func(opt api.QuestionOption, i int) kx.Node {
		isOther := hasOther && i == len(options)-1
		isFocused := i == props.Form.cursor
		isEditingOther := isOther && props.Form.editing && !props.Form.canceling

		isSelected := false
		if isOther {
			isSelected = strings.TrimSpace(ans.Text) != "" || isEditingOther
		} else if i < len(props.Question.Options) {
			isSelected = slices.Contains(ans.Selected, opt.ID)
		}

		mark := icon.CircleOutlineGlyph.For(props.Mode)
		if isMulti {
			mark = icon.TodoPendingGlyph.For(props.Mode)
			if isSelected {
				mark = icon.TodoDoneGlyph.For(props.Mode)
			}
		} else if isSelected {
			mark = icon.CircleFilledGlyph.For(props.Mode)
		}

		markStyle := sheet.MutedMark
		if isSelected {
			markStyle = sheet.SelectedMark
		}

		cursorNode := ui.Span.Style(sheet.MutedMark, kx.Text("  "))
		if isFocused {
			cursorNode = ui.Span.Style(sheet.Cursor, kx.Text("❯ "))
		}

		if isEditingOther {
			return ui.Box.Style(
				sheet.Row,
				cursorNode,
				ui.Span.Style(markStyle, kx.Text(mark+" ")),
				ui.Span.Style(sheet.InputLabel, kx.Text("Other: ")),
				ui.Input(ui.InputProps{
					Ref:              props.InputRef,
					Value:            props.Form.input,
					Placeholder:      "Type your custom answer…",
					PlaceholderStyle: sheet.Placeholder,
					Disabled:         props.Form.submitting,
					Style:            sheet.Input,
					OnValueChange:    props.OnInputChange,
					OnKeyDown:        props.OnInputKey,
				}),
			)
		}

		labelText := opt.Label
		if isOther && strings.TrimSpace(ans.Text) != "" {
			labelText = "Other: " + strings.TrimSpace(ans.Text)
		}

		labelStyle := sheet.Option
		if isFocused {
			labelStyle = sheet.FocusedOption
		}

		mainLabel, isRecommended := strings.CutSuffix(labelText, " (Recommended)")

		optionProps := ui.BoxProps{Style: sheet.Row}

		if !props.Form.submitting && !props.Form.canceling {
			idx := i
			optionProps.Style = sheet.Row.Hover(sheet.RowHover)
			optionProps.OnMouseEnter = func(*event.MouseEvent) {
				if props.OnHover != nil {
					props.OnHover(idx)
				}
			}
			optionProps.OnClick = func(ev *event.MouseEvent) {
				if ev.Button == event.ButtonLeft && props.OnSelect != nil {
					props.OnSelect(idx)
				}
			}
		}

		return kx.Fragment(
			ui.Box(
				optionProps,
				cursorNode,
				ui.Span.Style(markStyle, kx.Text(mark+" ")),
				ui.Span.Style(labelStyle, kx.Text(mainLabel)),
				kx.If(isRecommended, func() kx.Node {
					return ui.Span.Style(sheet.Recommended, kx.Text(" (Recommended)"))
				}),
			),
			kx.If(
				opt.Description != "",
				func() kx.Node { return questionLine(sheet.OptionDescRow, sheet.OptionDesc, opt.Description) },
			),
		)
	})
})

type questionForm struct {
	step       int
	cursor     int
	answers    []api.QuestionAnswer
	answered   []bool
	editing    bool
	input      string
	canceling  bool
	submitting bool
	err        string
}

func newQuestionForm(req api.QuestionRequest) questionForm {
	f := questionForm{
		answers:  make([]api.QuestionAnswer, len(req.Questions)),
		answered: make([]bool, len(req.Questions)),
	}
	for i, q := range req.Questions {
		f.answers[i].Question = q.Question
	}

	if len(req.Questions) > 0 && req.Questions[0].Type == string(api.QuestionTypeText) {
		f.editing = true
	}

	return f
}

func questionLabel(q api.Question) string {
	if strings.TrimSpace(q.Label) != "" {
		return q.Label
	}

	words := strings.Fields(q.Question)
	if len(words) > 3 {
		words = words[:3]
	}

	return strings.Join(words, " ")
}

func questionAnswerText(q api.Question, answer api.QuestionAnswer) string {
	if q.Type == string(api.QuestionTypeConfirm) {
		if answer.Confirmed != nil && *answer.Confirmed {
			return "Yes"
		}

		return "No"
	}
	var parts []string

	for _, id := range answer.Selected {
		label := id
		for _, opt := range q.Options {
			if opt.ID == id {
				label, _ = strings.CutSuffix(opt.Label, " (Recommended)")
				break
			}
		}
		parts = append(parts, label)
	}

	if strings.TrimSpace(answer.Text) != "" {
		parts = append(parts, answer.Text)
	}

	return strings.Join(parts, ", ")
}

func questionBindings(req api.QuestionRequest, f questionForm) []components.KeyBinding {
	if f.step == len(req.Questions) {
		enterLabel := "Submit"
		if f.cursor >= 0 && f.cursor < len(req.Questions) {
			enterLabel = "Edit answer"
		}

		return []components.KeyBinding{
			{Key: "↑/↓", Label: "Navigate"},
			{Key: "enter", Label: enterLabel},
			{Key: "←", Label: "Back"},
			{Key: "esc", Label: "Cancel"},
		}
	}

	q := req.Questions[f.step]

	if f.editing && q.Type != string(api.QuestionTypeText) {
		return []components.KeyBinding{
			{Key: "enter", Label: "Confirm"},
			{Key: "esc", Label: "Back to options"},
		}
	}

	enterLabel := "Next"
	if len(req.Questions) == 1 {
		enterLabel = "Submit"
	}

	if f.editing && q.Type == string(api.QuestionTypeText) {
		bindings := []components.KeyBinding{
			{Key: "enter", Label: enterLabel},
			{Key: "esc", Label: "Cancel"},
		}
		if len(req.Questions) > 1 {
			bindings = append(bindings, components.KeyBinding{Key: "shift+tab/tab", Label: "Questions"})
		}

		return bindings
	}

	bindings := []components.KeyBinding{
		{Key: "↑/↓", Label: "Navigate"},
	}

	if q.Type == string(api.QuestionTypeMulti) {
		bindings = append(bindings, components.KeyBinding{Key: "space", Label: "Toggle"})
	}

	bindings = append(
		bindings,
		components.KeyBinding{Key: "enter", Label: enterLabel},
		components.KeyBinding{Key: "esc", Label: "Cancel"},
	)

	if len(req.Questions) > 1 {
		bindings = append(bindings, components.KeyBinding{Key: "←/→", Label: "Questions"})
	}

	return bindings
}

func questionLine(width, s style.Style, text string) kx.Node {
	return ui.Box.Style(width, ui.Span.Style(s, kx.Text(text)))
}
