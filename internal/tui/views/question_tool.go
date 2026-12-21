package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type QuestionToolStyles struct {
	Header   style.Style
	Question style.Style
	Answer   style.Style
	Row      style.Style
	Prefix   style.Style
	Column   style.Style
}

func NewQuestionToolStyles(s *theme.Scheme) *QuestionToolStyles {
	common := styles.NewCommon(s)

	return &QuestionToolStyles{
		Header: style.S().
			Bold(true).
			Foreground(s.Color.Text.Accent).
			WhiteSpace(style.WhiteSpacePreWrap).
			Flex(0, 1).
			MinWidth(style.Cells(0)),
		Question: common.Secondary.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere).
			Flex(1, 1).
			MinWidth(style.Cells(0)),
		Answer: common.Title.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere).
			Flex(1, 1).
			MinWidth(style.Cells(0)),
		Row: common.Row.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)),
		Prefix: style.S().
			WhiteSpace(style.WhiteSpacePre).
			Flex(0, 0),
		Column: common.Column.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)),
	}
}

var QuestionToolWidget = kx.FC("QuestionToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewQuestionToolStyles)
	tools := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := useToolInput[api.AskQuestionInput](tool)
	decodedOutput := useToolOutput[api.AskQuestionOutput](tool)
	var output api.AskQuestionOutput

	answered := tool.Response != nil && !tool.Response.IsError
	if answered {
		output = decodedOutput
	}

	if tool.Question != nil {
		input.Questions = tool.Question.Request.Questions
		output = api.AskQuestionOutput{
			Answers:  tool.Question.Response.Answers,
			Canceled: tool.Question.Response.Canceled,
		}
		answered = true
	}

	if len(input.Questions) == 0 && answered {
		for _, answer := range output.Answers {
			input.Questions = append(input.Questions, api.Question{Question: answer.Question})
		}
	}

	heading := "Asking questions:"
	if len(input.Questions) == 1 {
		heading = "Asking question:"
	}

	if answered {
		heading = "Questions asked:"
		if len(input.Questions) == 1 {
			heading = "Question asked:"
		}
	}

	if tool.Response != nil && tool.Response.IsError {
		heading = "Unable to ask questions:"
	} else if !answered && tool.Status == state.ToolInterrupted {
		heading = "Questions interrupted:"
	}

	row := func(prefix, text string, textStyle style.Style) kx.Node {
		return ui.Box.Style(
			sheet.Row,
			ui.Span.Style(sheet.Prefix, kx.Text(prefix)),
			ui.Span.Style(textStyle, kx.Text(text)),
		)
	}
	headerRow := ui.Box.Style(
		sheet.Row,
		ui.Span.Style(sheet.Header, kx.Text(heading)),
		ToolAutoApprovedBadge.Props(MessageToolProps{Tool: tool}),
	)
	children := []kx.Node{headerRow}

	for i, q := range input.Questions {
		if strings.TrimSpace(q.Question) == "" {
			continue
		}

		children = append(children, row("  ", q.Question, sheet.Question))
		if answered && !output.Canceled && i < len(output.Answers) {
			answer := questionAnswerText(q, output.Answers[i])
			if answer != "" {
				children = append(children, row("    > ", answer, sheet.Answer))
			}
		}
	}

	if answered && output.Canceled {
		children = append(children, row("    > ", "Canceled", sheet.Answer))
	}

	if err := toolErrorSubline(tool, tools); err != nil {
		children = append(children, ToolSubline.Props(ToolSublineProps{Subline: err, Prefix: toolSublineLastPrefix}))
	}

	return ui.Box.Style(sheet.Column, children...)
})
