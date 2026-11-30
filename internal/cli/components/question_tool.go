package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type questionToolStyles struct {
	Header   style.Style
	Question style.Style
	Answer   style.Style
	Row      style.Style
	Prefix   style.Style
	Column   style.Style
}

func newQuestionToolStyles(s *theme.Scheme) *questionToolStyles {
	common := styles.NewCommon(s)

	return &questionToolStyles{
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
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)),
		Prefix: style.S().
			WhiteSpace(style.WhiteSpacePre).
			Flex(0, 0),
		Column: common.Column.
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)),
	}
}

type questionToolProps struct {
	Tool state.ToolPart
}

func questionToolWidget(props questionToolProps) kitex.Node {
	return questionToolWidgetFC.Props(props)
}

var questionToolWidgetFC = kitex.FC("QuestionToolWidget", func(props questionToolProps) kitex.Node {
	sheet := styles.Use(newQuestionToolStyles)
	tools := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.AskQuestionInput](tool.Call)
	var output api.AskQuestionOutput

	answered := tool.Response != nil && !tool.Response.IsError
	if answered {
		output = parseToolOutput[api.AskQuestionOutput](tool.Response)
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

	row := func(prefix, text string, textStyle style.Style) kitex.Node {
		return kitex.Box.Style(
			sheet.Row,
			kitex.Span.Style(sheet.Prefix, kitex.Text(prefix)),
			kitex.Span.Style(textStyle, kitex.Text(text)),
		)
	}
	headerRow := kitex.Box.Style(
		sheet.Row,
		kitex.Span.Style(sheet.Header, kitex.Text(heading)),
		toolAutoApprovedBadgeView.Props(tool),
	)
	children := []kitex.Node{headerRow}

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
		children = append(children, toolSublineView.Props(toolSublineProps{sub: err, prefix: toolSublineLastPrefix}))
	}

	return kitex.Box.Style(sheet.Column, children...)
})

func QuestionToolRenderer(tool state.ToolPart) kitex.Node {
	return questionToolWidget(questionToolProps{Tool: tool})
}
