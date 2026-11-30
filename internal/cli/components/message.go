package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type MessageProps struct {
	Message store.Message
}

func Message(props MessageProps) kitex.Node {
	return messageFC.Props(props)
}

var messageFC = kitex.FC("Message", func(props MessageProps) kitex.Node {
	switch props.Message.Role {
	case api.RoleUser:
		return UserMessage(props)
	case api.RoleAssistant:
		return AssistantMessage(props)
	case api.RoleSystem:
		return SystemMessage(props)
	case api.RoleTool:
		return messageBody(props.Message)
	default:
		return messageError(fmt.Sprintf("Unable to render message: unsupported role %q", props.Message.Role))
	}
})

func UserMessage(props MessageProps) kitex.Node {
	return userMessageFC.Props(props)
}

var userMessageFC = kitex.FC("UserMessage", func(props MessageProps) kitex.Node {
	scheme := theme.UseTheme()

	parts := messageParts(props.Message)
	if len(parts) == 0 {
		return nil
	}
	rowStyle := messageStyle.FlexDirection(style.FlexRow).Bold(true).Foreground(scheme.Color.Icon.Primary)

	return kitex.Box(kitex.BoxProps{Key: props.Message.ID, Style: rowStyle},
		kitex.Span.Style(
			style.S().
				WhiteSpace(style.WhiteSpaceNoWrap).
				Flex(0, 0).
				Bold(true).
				Foreground(scheme.Color.Icon.Primary), kitex.Text("> ")),
		kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexColumn).
				Flex(1, 1).
				MinWidth(style.Cells(0)), parts...),
	)
})

func AssistantMessage(props MessageProps) kitex.Node {
	return assistantMessageFC.Props(props)
}

var assistantMessageFC = kitex.FC("AssistantMessage", func(props MessageProps) kitex.Node {
	return messageBody(props.Message)
})

func SystemMessage(props MessageProps) kitex.Node {
	return systemMessageFC.Props(props)
}

var systemMessageFC = kitex.FC("SystemMessage", func(props MessageProps) kitex.Node {
	scheme := theme.UseTheme()

	parts := messageParts(props.Message)
	if len(parts) == 0 {
		return nil
	}
	rowStyle := messageStyle.FlexDirection(style.FlexRow).Foreground(scheme.Color.Text.Secondary)

	return kitex.Box(kitex.BoxProps{Key: props.Message.ID, Style: rowStyle},
		kitex.Span.Style(
			style.S().WhiteSpace(style.WhiteSpaceNoWrap).Flex(0, 0), kitex.Text("[system] ")),
		kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexColumn).
				Flex(1, 1).
				MinWidth(style.Cells(0)), parts...),
	)
})

var messageStyle = style.S().
	Display(style.DisplayFlex).
	FlexDirection(style.FlexColumn).
	Width(style.Percent(100)).
	MaxWidth(style.Percent(100)).
	MinWidth(style.Cells(0)).
	MarginBottom(1)

func messageBody(message store.Message) kitex.Node {
	parts := messageParts(message)
	if len(parts) == 0 {
		return nil
	}

	return kitex.Box(kitex.BoxProps{Key: message.ID, Style: messageStyle}, parts...)
}

func messageParts(message store.Message) []kitex.Node {
	scheme := theme.UseTheme()

	parts := make([]kitex.Node, 0, len(message.Parts))
	for _, part := range message.Parts {
		var node kitex.Node

		switch part.Type {
		case store.PartText:
			if strings.TrimSpace(part.Text.Text) == "" {
				continue
			}

			switch message.Role {
			case api.RoleUser:
				text := part.Text.Text
				if strings.Contains(text, "<embedded_skill") {
					skillName := extractEmbeddedSkillName(text)
					cmdText := extractEmbeddedSkillCommand(text)
					node = kitex.Box.Style(
						style.S().FlexDirection(style.FlexRow).AlignItems(style.AlignCenter),
						kitex.Span.Style(
							style.S().
								WhiteSpace(style.WhiteSpacePreWrap).
								Bold(true).
								Foreground(scheme.Color.Icon.Primary), kitex.Text(cmdText+" ")),
						kitex.Span.Style(
							style.S().Bold(true).Foreground(scheme.Color.Text.Secondary),
							kitex.Textf("[Skill: %s]", skillName)),
					)
				} else if len(message.Attachments) > 0 {
					node = uicomponents.Markdown(uicomponents.MarkdownProps{
						Source:      text,
						Attachments: message.Attachments,
						Style: style.S().
							WhiteSpace(style.WhiteSpacePreWrap).
							OverflowWrap(style.OverflowWrapAnywhere).
							Bold(true).
							Foreground(scheme.Color.Icon.Primary),
					})
				} else {
					node = kitex.Span.Style(
						style.S().
							WhiteSpace(style.WhiteSpacePreWrap).
							OverflowWrap(style.OverflowWrapAnywhere).
							Bold(true).
							Foreground(scheme.Color.Icon.Primary), kitex.Text(part.Text.Text))
				}
			case api.RoleSystem:
				node = kitex.Span.Style(
					style.S().WhiteSpace(style.WhiteSpacePreWrap).OverflowWrap(style.OverflowWrapAnywhere),
					kitex.Text(part.Text.Text))
			default:
				node = MessageText(MessageTextProps{Text: part.Text.Text})
			}
		case store.PartThought:
			if strings.TrimSpace(part.Thought.Text) == "" {
				continue
			}
			node = MessageThought(MessageThoughtProps{Text: part.Thought.Text, Streaming: part.Thought.Streaming})
		case store.PartTool:
			node = MessageTool(MessageToolProps{Tool: *part.Tool})
		case store.PartMedia:
			if part.Media == nil {
				continue
			}

			label := part.Media.Media.DisplayName
			if label == "" {
				label = string(part.Media.BlockType)
			}

			if part.Media.Media.MIMEType != "" {
				meta := part.Media.Media.MIMEType
				if part.Media.Media.ByteSize > 0 {
					meta += ", " + format.Bytes(part.Media.Media.ByteSize)
				}
				label = fmt.Sprintf("%s (%s)", label, meta)
			}
			node = kitex.Box.Style(
				style.S().
					Display(style.DisplayFlex).
					FlexDirection(style.FlexRow).
					AlignItems(style.AlignCenter).
					Background(scheme.Color.Surface.Elevated).
					PaddingHorizontal(1).
					Gap(1),
				icon.FileIcon(icon.FileIconProps{Path: part.Media.Media.DisplayName}),
				kitex.Span.Style(
					style.S().Bold(true).Foreground(scheme.Color.Text.Primary), kitex.Text(label)),
			)
		default:
			node = messageError(fmt.Sprintf("Unable to render message part: unsupported type %q", part.Type))
		}
		parts = append(parts, kitex.Box(kitex.BoxProps{
			Key: part.ID,
			Style: style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexColumn).
				Width(style.Percent(100)).
				MinWidth(style.Cells(0)),
		}, node))
	}

	return parts
}

func messageError(text string) kitex.Node {
	return messageErrorFC.Props(text)
}

var messageErrorFC = kitex.FC("MessageError", func(text string) kitex.Node {
	scheme := theme.UseTheme()
	textStyle := style.S().
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere).
		Foreground(scheme.Color.Text.Error)

	return kitex.Span.Style(textStyle, kitex.Text(text))
})

func extractEmbeddedSkillName(s string) string {
	idx := strings.Index(s, "<embedded_skill name=\"")
	if idx == -1 {
		return ""
	}
	start := idx + len("<embedded_skill name=\"")

	end := strings.Index(s[start:], "\"")
	if end == -1 {
		return ""
	}

	return s[start : start+end]
}

func extractEmbeddedSkillCommand(s string) string {
	if _, after, ok := strings.Cut(s, "The user invoked: "); ok {
		after := after
		line, _, _ := strings.Cut(after, "\n")

		return strings.TrimSpace(line)
	}

	if _, after, ok := strings.Cut(s, "The user explicitly invoked the skill \""); ok {
		after := after
		line, _, _ := strings.Cut(after, "\"")

		return strings.TrimSpace(line)
	}

	name := extractEmbeddedSkillName(s)
	if name != "" {
		return "/" + name
	}

	return ""
}
