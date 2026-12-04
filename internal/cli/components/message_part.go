package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type messageThoughtStyles struct {
	Row     style.Style
	Label   style.Style
	Details style.Style
}

func newMessageThoughtStyles(s *theme.Scheme) *messageThoughtStyles {
	common := styles.NewCommon(s)

	return &messageThoughtStyles{
		Row: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			Width(style.Percent(100)).
			MaxWidth(style.Percent(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		Label: common.Secondary.
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		Details: common.Secondary.
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 1).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden).
			TextOverflow(style.TextOverflowEllipsis),
	}
}

type MessageToolProps struct {
	Key  string
	Tool state.ToolPart
}

func MessageTool(props MessageToolProps) kitex.Node {
	var name string
	if props.Tool.Call != nil {
		name = props.Tool.Call.Name
	}

	if name == "" && props.Tool.Response != nil {
		name = props.Tool.Response.Name
	}

	switch name {
	case "view":
		return ViewToolWidget.Props(props)
	case "ls":
		return LsToolWidget.Props(props)
	case "glob":
		return GlobToolWidget.Props(props)
	case "grep":
		return GrepToolWidget.Props(props)
	case "load_skill":
		return LoadSkillToolWidget(props)
	case "load_rule":
		return LoadRuleToolWidget(props)
	case "write":
		return WriteToolWidget.Props(props)
	case "edit":
		return EditToolWidget.Props(props)
	case "remove":
		return RemoveToolWidget.Props(props)
	case "bash":
		return BashToolWidget.Props(props)
	case "web_fetch":
		return WebFetchToolWidget.Props(props)
	case "web_search":
		return WebSearchToolWidget.Props(props)
	case "download":
		return DownloadToolWidget.Props(props)
	case "tasks":
		return TasksToolWidget.Props(props)
	case "invoke_agent":
		return InvokeAgentToolWidget.Props(props)
	case "manage_agents":
		return ManageAgentsToolWidget.Props(props)
	case "todos":
		return TodosToolWidget.Props(props)
	case "ask_question":
		return QuestionToolWidget.Props(props)
	case "enter_plan_mode":
		return EnterPlanToolWidget.Props(props)
	case "exit_plan_mode":
		return ExitPlanToolWidget.Props(props)
	case "tool_search":
		return ToolSearchToolWidget.Props(props)
	default:
		return ToolDefaultWidget.Props(props)
	}
}

type MessageTextProps struct {
	Key         string
	Text        string
	Annotations []api.Annotation
}

func MessageText(props MessageTextProps) kitex.Node {
	citations := api.UniqueCitations(props.Annotations)
	if len(citations) == 0 {
		return uicomponents.Markdown(uicomponents.MarkdownProps{Source: props.Text})
	}

	return MessageSources.Props(MessageSourcesProps{
		Key:       props.Key,
		Text:      props.Text,
		Citations: citations,
	})
}

type MessageSourcesProps struct {
	Key       string
	Text      string
	Citations []api.Annotation
}

var MessageSources = kitex.FC("MessageSources", func(props MessageSourcesProps) kitex.Node {
	common := styles.UseCommon()
	source := common.Muted.
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)

	return kitex.Box.Style(common.Column.Display(style.DisplayFlex),
		kitex.If(strings.TrimSpace(props.Text) != "", func() kitex.Node {
			return uicomponents.Markdown(uicomponents.MarkdownProps{Source: props.Text})
		}),
		kitex.Span.Style(common.Muted, kitex.Text("Sources")),
		kitex.Map(props.Citations, func(citation api.Annotation, i int) kitex.Node {
			label := citation.URL
			if citation.Title != "" && citation.Title != citation.URL {
				label = citation.Title + " · " + citation.URL
			}

			return kitex.Span.Style(source, kitex.Textf("[%d] %s", i+1, label))
		}),
	)
})

type MessageThoughtProps struct {
	Key       string
	Text      string
	Streaming bool
}

var MessageThought = kitex.FC("MessageThought", func(props MessageThoughtProps) kitex.Node {
	sheet := styles.Use(newMessageThoughtStyles)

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

	return kitex.Box.Style(sheet.Row,
		kitex.Span.Style(sheet.Label, kitex.Text(prefix)),
		kitex.Span.Style(sheet.Details, kitex.Text(line)),
		kitex.Span.Style(sheet.Label, kitex.Text(")")),
	)
})
