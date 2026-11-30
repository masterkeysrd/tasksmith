package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type MessageToolProps struct {
	Tool store.ToolPart
}

func MessageTool(props MessageToolProps) kitex.Node {
	return messageToolFC.Props(props)
}

var messageToolFC = kitex.FC("MessageTool", func(props MessageToolProps) kitex.Node {
	var name string
	if props.Tool.Call != nil {
		name = props.Tool.Call.Name
	}

	if name == "" && props.Tool.Response != nil {
		name = props.Tool.Response.Name
	}

	switch name {
	case "view":
		return ViewToolRenderer(props.Tool)
	case "ls":
		return LsToolRenderer(props.Tool)
	case "glob":
		return GlobToolRenderer(props.Tool)
	case "grep":
		return GrepToolRenderer(props.Tool)
	case "load_skill":
		return LoadSkillToolWidget(LoadSkillToolWidgetProps(props))
	case "load_rule":
		return LoadRuleToolWidget(LoadRuleToolWidgetProps(props))
	case "write":
		return WriteToolRenderer(props.Tool)
	case "edit":
		return EditToolRenderer(props.Tool)
	case "remove":
		return RemoveToolRenderer(props.Tool)
	case "bash":
		return BashToolRenderer(props.Tool)
	case "web_fetch":
		return WebFetchToolRenderer(props.Tool)
	case "web_search":
		return WebSearchToolRenderer(props.Tool)
	case "download":
		return DownloadToolRenderer(props.Tool)
	case "tasks":
		return TasksToolRenderer(props.Tool)
	case "invoke_agent":
		return InvokeAgentToolRenderer(props.Tool)
	case "manage_agents":
		return ManageAgentsToolRenderer(props.Tool)
	case "todos":
		return TodosToolRenderer(props.Tool)
	case "ask_question":
		return QuestionToolRenderer(props.Tool)
	case "enter_plan_mode", "exit_plan_mode":
		return PlanToolRenderer(props.Tool)
	case "tool_search":
		return ToolSearchToolRenderer(props.Tool)
	default:
		return DefaultToolRenderer(props.Tool)
	}
})

type MessageTextProps struct {
	Text string
}

func MessageText(props MessageTextProps) kitex.Node {
	return messageTextFC.Props(props)
}

var messageTextFC = kitex.FC("MessageText", func(props MessageTextProps) kitex.Node {
	return uicomponents.Markdown(uicomponents.MarkdownProps{Source: props.Text})
})

type MessageThoughtProps struct {
	Text      string
	Streaming bool
}

func MessageThought(props MessageThoughtProps) kitex.Node {
	return messageThoughtFC.Props(props)
}

var messageThoughtFC = kitex.FC("MessageThought", func(props MessageThoughtProps) kitex.Node {
	scheme := theme.UseTheme()

	text := strings.TrimSpace(props.Text)
	if text == "" {
		return nil
	}
	line, _, multiline := strings.Cut(text, "\n")

	line = strings.TrimSpace(line)
	if multiline {
		line = strings.TrimRight(line, ". ") + "..."
	}

	prefix := "● Thought ("
	if props.Streaming {
		prefix = "○ Thinking ("
	}
	rowStyle := style.S().
		Display(style.DisplayFlex).
		FlexDirection(style.FlexRow).
		Width(style.Percent(100)).
		MaxWidth(style.Percent(100)).
		MinWidth(style.Cells(0)).
		Overflow(style.OverflowHidden)

	labelStyle := style.S().WhiteSpace(style.WhiteSpaceNoWrap).Flex(0, 0).Foreground(scheme.Color.Text.Secondary)
	detailsStyle := style.S().
		WhiteSpace(style.WhiteSpaceNoWrap).
		Flex(0, 1).
		MinWidth(style.Cells(0)).
		Overflow(style.OverflowHidden).
		TextOverflow(style.TextOverflowEllipsis).
		Foreground(scheme.Color.Text.Secondary)

	return kitex.Box.Style(rowStyle,
		kitex.Span.Style(labelStyle, kitex.Text(prefix)),
		kitex.Span.Style(detailsStyle, kitex.Text(line)),
		kitex.Span.Style(labelStyle, kitex.Text(")")),
	)
})
