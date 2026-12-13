package components

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type QuestionPromptStyles struct {
	Primary, Secondary, Answer, Input, Title, ActiveTab, InactiveTab, Width, Row, TabRow, Error, Panel style.Style
}

func NewQuestionPromptStyles(s *theme.Scheme) QuestionPromptStyles {
	c := styles.NewCommon(s)
	primary := c.Primary.
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)
	answer := primary.Bold(true)
	highlight := style.S().
		Bold(true).
		Foreground(s.Color.Icon.Primary)
	row := c.Row.Width(style.Pct(100))

	return QuestionPromptStyles{
		Primary: primary,
		Secondary: c.Secondary.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Answer:      answer,
		Input:       answer.Flex(1),
		Title:       highlight.WhiteSpace(style.WhiteSpacePreWrap),
		ActiveTab:   highlight.WhiteSpace(style.WhiteSpacePre),
		InactiveTab: c.Secondary.WhiteSpace(style.WhiteSpacePre),
		Width:       style.S().Width(style.Pct(100)),
		Row:         row,
		TabRow:      row.MarginTop(1),
		Error:       c.Error,
		Panel: c.Column.
			Border(style.RoundedBorder().Color(s.Color.Border.Default)).
			Padding(0, 1).
			Width(style.Pct(100)),
	}
}

type QuestionPromptProps struct {
	Request  api.QuestionRequest
	OnSubmit func(api.QuestionRequest, api.QuestionResponse, func(error))
}

var QuestionPrompt = kx.FC("QuestionPrompt", func(props QuestionPromptProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)
	form, setForm := kx.UseStateFunc(func() questionForm {
		return newQuestionForm(props.Request)
	})
	inputRef := kx.UseRef[dom.Element](nil)
	f := form()
	req := props.Request
	trail.UseFocus(inputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  f.editing && !f.canceling && !f.submitting,
	})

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
			if k.MatchString("enter") {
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

	review := f.step == len(req.Questions)

	var content kx.Node
	if review {
		content = QuestionReview.Props(QuestionReviewProps{
			Questions: req.Questions,
			Answers:   f.answers,
		})
	} else {
		q := req.Questions[f.step]
		content = kx.Fragment(
			questionLine(sheet.Width, sheet.Title, q.Question),
			questionLine(sheet.Width, sheet.Secondary, q.Description),
			trail.Newline(1),
			QuestionOptions.Props(QuestionOptionsProps{
				Question: q,
				Form:     f,
			}),
			kx.If(f.editing && !f.canceling, func() kx.Node {
				return term.Box.Style(sheet.Row,
					term.Span.Style(sheet.Primary, kx.Text("Answer: ")),
					term.Input(term.InputProps{
						Ref:   inputRef,
						Value: f.input,
						Style: sheet.Input,
						OnValueChange: func(val string) {
							n := form()
							n.input = val
							setForm(n)
						},
						OnKeyDown: func(ke *event.KeyEvent) {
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
						},
					}),
				)
			}),
		)
	}

	return term.Box.Style(
		sheet.Panel,
		questionLine(sheet.Width, sheet.Title, cmp.Or(req.Title, "Question")),
		kx.If(
			req.Description != "",
			func() kx.Node { return questionLine(sheet.Width, sheet.Secondary, req.Description) },
		),
		QuestionTabs.Props(QuestionTabsProps{
			Questions: req.Questions,
			Step:      f.step,
		}),
		trail.Newline(1),
		content,
		kx.If(f.canceling, func() kx.Node {
			return questionLine(sheet.Width, sheet.Title, "Cancel this question? y/enter: yes  n/esc: no")
		}),
		kx.If(f.submitting, func() kx.Node { return questionLine(sheet.Width, sheet.Secondary, "Submitting…") }),
		kx.If(f.err != "", func() kx.Node { return questionLine(sheet.Width, sheet.Error, f.err) }),
		kx.If(!f.submitting && !f.canceling, func() kx.Node {
			return components.KeyboardHint.Props(components.KeyboardHintProps{Bindings: questionBindings(req, f)})
		}),
	)
})

type QuestionTabsProps struct {
	Questions []api.Question
	Step      int
}

var QuestionTabs = kx.FC("QuestionTabs", func(props QuestionTabsProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)

	if len(props.Questions) < 2 {
		return nil
	}
	tab := func(label string, index int) kx.Node {
		if index == props.Step {
			label = "[" + label + "]"
		}

		return kx.Fragment(
			kx.If(index > 0, func() kx.Node { return term.Span.Style(sheet.InactiveTab, kx.Text("  ")) }),
			term.Span.Style(sheet.InactiveTab.When(index == props.Step, sheet.ActiveTab), kx.Text(label)),
		)
	}

	return term.Box.Style(sheet.TabRow, kx.Map(props.Questions, func(q api.Question, i int) kx.Node {
		return tab(fmt.Sprintf("%d %s", i+1, questionLabel(q)), i)
	}), tab("Review", len(props.Questions)))
})

type QuestionReviewProps struct {
	Questions []api.Question
	Answers   []api.QuestionAnswer
}

var QuestionReview = kx.FC("QuestionReview", func(props QuestionReviewProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)

	return kx.Fragment(questionLine(sheet.Width, sheet.Title, "Review your answers"), trail.Newline(1),
		kx.Map(props.Questions, func(q api.Question, i int) kx.Node {
			return term.Box.Style(sheet.Row,
				term.Span.Style(sheet.Secondary, kx.Textf("%s: ", questionLabel(q))),
				term.Span.Style(sheet.Answer, kx.Text(questionAnswerText(q, props.Answers[i]))),
			)
		}), trail.Newline(1), questionLine(sheet.Width, sheet.Answer, "❯ Submit answers"))
})

type QuestionOptionsProps struct {
	Question api.Question
	Form     questionForm
}

var QuestionOptions = kx.FC("QuestionOptions", func(props QuestionOptionsProps) kx.Node {
	sheet := styles.Use(NewQuestionPromptStyles)

	switch api.QuestionType(props.Question.Type) {
	case api.QuestionTypeSingle, api.QuestionTypeMulti, api.QuestionTypeConfirm:
	default:
		return nil
	}

	options := props.Question.Options
	if props.Question.Type == string(api.QuestionTypeConfirm) {
		options = []api.QuestionOption{{Label: "Yes"}, {Label: "No"}}
	} else {
		options = append(slices.Clone(options), api.QuestionOption{Label: "Other — type an answer"})
	}

	return kx.Map(options, func(opt api.QuestionOption, i int) kx.Node {
		prefix := "  "
		if i == props.Form.cursor {
			prefix = "❯ "
		}

		mark := "○ "
		if props.Question.Type == string(api.QuestionTypeMulti) {
			mark = "[ ] "
			if i < len(props.Question.Options) &&
				slices.Contains(props.Form.answers[props.Form.step].Selected, opt.ID) ||
				i == len(props.Question.Options) && props.Form.answers[props.Form.step].Text != "" {
				mark = "[x] "
			}
		} else if i < len(props.Question.Options) &&
			slices.Contains(props.Form.answers[props.Form.step].Selected, opt.ID) ||
			i == len(props.Question.Options) &&
				props.Question.Type == string(api.QuestionTypeSingle) &&
				props.Form.answers[props.Form.step].Text != "" {
			mark = "● "
		}

		return kx.Fragment(
			questionLine(sheet.Width, sheet.Answer, prefix+mark+opt.Label),
			kx.If(
				opt.Description != "",
				func() kx.Node { return questionLine(sheet.Width, sheet.Secondary, "    "+opt.Description) },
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
				label = opt.Label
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
	bindings := []components.KeyBinding{
		{Key: "↑/↓", Label: "Navigate"},
		{Key: "enter", Label: "Next"},
		{Key: "esc", Label: "Cancel"},
	}
	if f.step < len(req.Questions) && req.Questions[f.step].Type == string(api.QuestionTypeMulti) {
		bindings = append(bindings, components.KeyBinding{Key: "space", Label: "Toggle"})
	}

	if len(req.Questions) > 1 {
		backKey := "←/→"
		if f.editing && req.Questions[f.step].Type == string(api.QuestionTypeText) {
			backKey = "shift+tab/tab"
		}
		bindings = append(bindings, components.KeyBinding{Key: backKey, Label: "Questions"})
	}

	return bindings
}

func questionLine(width, face style.Style, text string) kx.Node {
	return term.Box.Style(width, term.Span.Style(face, kx.Text(text)))
}
