package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type MessageToolProps struct {
	Key  string
	Tool state.ToolPart
}

func MessageTool(props MessageToolProps) kx.Node {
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
		return LoadSkillToolWidget.Props(props)
	case "load_rule":
		return LoadRuleToolWidget.Props(props)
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

func MessageText(props MessageTextProps) kx.Node {
	citations := api.UniqueCitations(props.Annotations)
	if len(citations) == 0 {
		return uicomponents.Markdown.Props(uicomponents.MarkdownProps{Source: props.Text})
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

var MessageSources = kx.FC("MessageSources", func(props MessageSourcesProps) kx.Node {
	common := styles.UseCommon()
	source := common.Muted.
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)

	return term.Box.Style(common.Column.Display(style.DisplayFlex),
		kx.If(strings.TrimSpace(props.Text) != "", func() kx.Node {
			return uicomponents.Markdown.Props(uicomponents.MarkdownProps{Source: props.Text})
		}),
		term.Span.Style(common.Muted, kx.Text("Sources")),
		kx.Map(props.Citations, func(citation api.Annotation, i int) kx.Node {
			label := citation.URL
			if citation.Title != "" && citation.Title != citation.URL {
				label = citation.Title + " · " + citation.URL
			}

			return term.Span.Style(source, kx.Textf("[%d] %s", i+1, label))
		}),
	)
})

type MessageThoughtStyles struct {
	Row     style.Style
	Label   style.Style
	Details style.Style
}

func NewMessageThoughtStyles(s *theme.Scheme) *MessageThoughtStyles {
	common := styles.NewCommon(s)

	return &MessageThoughtStyles{
		Row: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			Width(style.Pct(100)).
			MaxWidth(style.Pct(100)).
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

type MessageThoughtProps struct {
	Key       string
	Text      string
	Streaming bool
}

var MessageThought = kx.FC("MessageThought", func(props MessageThoughtProps) kx.Node {
	sheet := styles.Use(NewMessageThoughtStyles)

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

	return term.Box.Style(sheet.Row,
		term.Span.Style(sheet.Label, kx.Text(prefix)),
		term.Span.Style(sheet.Details, kx.Text(line)),
		term.Span.Style(sheet.Label, kx.Text(")")),
	)
})
