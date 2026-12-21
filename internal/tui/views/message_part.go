package components

import (
	"strings"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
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

	return ui.Box.Style(common.Column.Display(style.DisplayFlex),
		kx.If(strings.TrimSpace(props.Text) != "", func() kx.Node {
			return uicomponents.Markdown.Props(uicomponents.MarkdownProps{Source: props.Text})
		}),
		ui.Span.Style(common.Muted, kx.Text("Sources")),
		kx.Map(props.Citations, func(citation api.Annotation, i int) kx.Node {
			label := citation.URL
			if citation.Title != "" && citation.Title != citation.URL {
				label = citation.Title + " · " + citation.URL
			}

			return ui.Span.Style(source, kx.Textf("[%d] %s", i+1, label))
		}),
	)
})

type MessageThoughtStyles struct {
	Column        style.Style
	Row           style.Style
	Label         style.Style
	LabelActive   style.Style
	Details       style.Style
	DetailsActive style.Style
	Body          style.Style
}

func NewMessageThoughtStyles(s *theme.Scheme) *MessageThoughtStyles {
	common := styles.NewCommon(s)

	return &MessageThoughtStyles{
		Column: common.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)),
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
		LabelActive: common.Primary.
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		Details: common.Secondary.
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 1).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden).
			TextOverflow(style.TextOverflowEllipsis),
		DetailsActive: common.Primary.
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 1).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden).
			TextOverflow(style.TextOverflowEllipsis),
		Body: common.Secondary.
			PaddingLeft(2).
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
	}
}

type MessageThoughtProps struct {
	Key       string
	Text      string
	Streaming bool
}

var MessageThought = kx.FC("MessageThought", func(props MessageThoughtProps) kx.Node {
	sheet := styles.Use(NewMessageThoughtStyles)
	interactive := kx.UseContext(TranscriptInteractiveCtx)
	expanded, setExpanded := kx.UseState(false)
	hovered, setHovered := kx.UseState(false)

	text := strings.TrimSpace(props.Text)
	if text == "" {
		return nil
	}
	line, _, multiline := strings.Cut(text, "\n")

	line = strings.TrimSpace(line)
	if multiline {
		line = strings.TrimRight(line, ". ") + "..."
	}

	prefix := "● Thought"
	if props.Streaming {
		prefix = "○ Thinking"
	}

	active := interactive && (expanded() || hovered())
	labelStyle := sheet.Label
	detailsStyle := sheet.Details

	if active {
		labelStyle = sheet.LabelActive
		detailsStyle = sheet.DetailsActive
	}

	if interactive && expanded() {
		return ui.Box.Style(sheet.Column,
			ui.Box(ui.BoxProps{
				Style: sheet.Row,
				OnClick: func(ev *event.MouseEvent) {
					if ev.Button == event.ButtonLeft {
						setExpanded.Update(func(v bool) bool { return !v })
					}
				},
				OnMouseEnter: func(*event.MouseEvent) { setHovered(true) },
				OnMouseLeave: func(*event.MouseEvent) { setHovered(false) },
			}, ui.Span.Style(labelStyle, kx.Text(prefix))),
			ui.Box.Style(sheet.Body, kx.Text(text)),
		)
	}

	headerProps := ui.BoxProps{Style: sheet.Row}
	if interactive {
		headerProps.OnClick = func(ev *event.MouseEvent) {
			if ev.Button == event.ButtonLeft {
				setExpanded.Update(func(v bool) bool { return !v })
			}
		}
		headerProps.OnMouseEnter = func(*event.MouseEvent) { setHovered(true) }
		headerProps.OnMouseLeave = func(*event.MouseEvent) { setHovered(false) }
	}

	return ui.Box(headerProps,
		ui.Span.Style(labelStyle, kx.Text(prefix+" (")),
		ui.Span.Style(detailsStyle, kx.Text(line)),
		ui.Span.Style(labelStyle, kx.Text(")")),
	)
})
