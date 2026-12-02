package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type messageStyles struct {
	UserPrefix   style.Style
	Parts        style.Style
	Prefix       style.Style
	Body         style.Style
	SkillRow     style.Style
	SkillCommand style.Style
	SkillLabel   style.Style
	UserText     style.Style
	SystemText   style.Style
	Media        style.Style
	MediaLabel   style.Style
	Part         style.Style
	Error        style.Style
	UserRow      style.Style
	SystemRow    style.Style
}

func newMessageStyles(s *theme.Scheme) *messageStyles {
	common := styles.NewCommon(s)
	body := style.S().
		Display(style.DisplayFlex).
		FlexDirection(style.FlexColumn).
		Width(style.Percent(100)).
		MaxWidth(style.Percent(100)).
		MinWidth(style.Cells(0)).
		MarginBottom(1)

	return &messageStyles{
		UserPrefix: style.S().
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0).
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		Parts: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Flex(1, 1).
			MinWidth(style.Cells(0)),
		Prefix: style.S().
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		Body:     body,
		SkillRow: common.Row.AlignItems(style.AlignCenter),
		SkillCommand: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		SkillLabel: common.Subtitle,
		UserText: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere).
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		SystemText: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Media: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			AlignItems(style.AlignCenter).
			Background(s.Color.Surface.Elevated).
			PaddingHorizontal(1).
			Gap(1),
		MediaLabel: common.Title,
		Part: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)),
		Error: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere).
			Foreground(s.Color.Text.Error),
		UserRow: body.
			FlexDirection(style.FlexRow).
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		SystemRow: body.
			FlexDirection(style.FlexRow).
			Foreground(s.Color.Text.Secondary),
	}
}

type MessageProps struct {
	Message state.Message
}

func Message(props MessageProps) kitex.Node {
	return messageFC.Props(props)
}

var messageFC = kitex.FC("Message", func(props MessageProps) kitex.Node {
	switch props.Message.Role {
	case api.RoleUser:
		return UserMessage(props)
	case api.RoleAssistant, api.RoleTool:
		return messageBodyFC.Props(props)
	case api.RoleSystem:
		return SystemMessage(props)
	default:
		return messageError(fmt.Sprintf("Unable to render message: unsupported role %q", props.Message.Role))
	}
})

func UserMessage(props MessageProps) kitex.Node {
	return userMessageFC.Props(props)
}

var userMessageFC = kitex.FC("UserMessage", func(props MessageProps) kitex.Node {
	sheet := styles.Use(newMessageStyles)

	parts := messageParts(props.Message, sheet)
	if len(parts) == 0 {
		return nil
	}

	return kitex.Box(kitex.BoxProps{Key: props.Message.ID, Style: sheet.UserRow},
		kitex.Span.Style(sheet.UserPrefix, kitex.Text("> ")),
		kitex.Box.Style(sheet.Parts, parts...),
	)
})

func AssistantMessage(props MessageProps) kitex.Node {
	return messageBodyFC.Props(props)
}

var messageBodyFC = kitex.FC("MessageBody", func(props MessageProps) kitex.Node {
	sheet := styles.Use(newMessageStyles)

	return messageBody(props.Message, sheet)
})

func SystemMessage(props MessageProps) kitex.Node {
	return systemMessageFC.Props(props)
}

var systemMessageFC = kitex.FC("SystemMessage", func(props MessageProps) kitex.Node {
	sheet := styles.Use(newMessageStyles)

	parts := messageParts(props.Message, sheet)
	if len(parts) == 0 {
		return nil
	}

	return kitex.Box(kitex.BoxProps{Key: props.Message.ID, Style: sheet.SystemRow},
		kitex.Span.Style(sheet.Prefix, kitex.Text("[system] ")),
		kitex.Box.Style(sheet.Parts, parts...),
	)
})

func messageBody(message state.Message, sheet *messageStyles) kitex.Node {
	parts := messageParts(message, sheet)
	if len(parts) == 0 {
		return nil
	}

	return kitex.Box(kitex.BoxProps{Key: message.ID, Style: sheet.Body}, parts...)
}

func messageParts(message state.Message, sheet *messageStyles) []kitex.Node {
	parts := make([]kitex.Node, 0, len(message.Parts))
	for _, part := range message.Parts {
		var node kitex.Node

		switch part.Type {
		case state.PartText:
			if strings.TrimSpace(part.Text.Text) == "" {
				continue
			}

			switch message.Role {
			case api.RoleUser:
				text := part.Text.Text
				switch {
				case strings.Contains(text, "<embedded_skill"):
					skillName := extractEmbeddedSkillName(text)
					cmdText := extractEmbeddedSkillCommand(text)
					node = kitex.Box.Style(
						sheet.SkillRow,
						kitex.Span.Style(sheet.SkillCommand, kitex.Text(cmdText+" ")),
						kitex.Span.Style(
							sheet.SkillLabel,
							kitex.Textf("[Skill: %s]", skillName)),
					)
				case len(message.Attachments) > 0:
					node = uicomponents.Markdown(uicomponents.MarkdownProps{
						Source:      text,
						Attachments: message.Attachments,
						Style:       sheet.UserText,
					})
				default:
					node = kitex.Span.Style(sheet.UserText, kitex.Text(part.Text.Text))
				}
			case api.RoleSystem:
				node = kitex.Span.Style(
					sheet.SystemText,
					kitex.Text(part.Text.Text))
			default:
				node = MessageText(MessageTextProps{Text: part.Text.Text})
			}
		case state.PartThought:
			if strings.TrimSpace(part.Thought.Text) == "" {
				continue
			}
			node = MessageThought(MessageThoughtProps{Text: part.Thought.Text, Streaming: part.Thought.Streaming})
		case state.PartTool:
			node = MessageTool(MessageToolProps{Tool: *part.Tool})
		case state.PartMedia:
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
				sheet.Media,
				icon.FileIcon(icon.FileIconProps{Path: part.Media.Media.DisplayName}),
				kitex.Span.Style(sheet.MediaLabel, kitex.Text(label)),
			)
		default:
			node = messageError(fmt.Sprintf("Unable to render message part: unsupported type %q", part.Type))
		}
		parts = append(parts, kitex.Box(kitex.BoxProps{
			Key:   part.ID,
			Style: sheet.Part,
		}, node))
	}

	return parts
}

func messageError(text string) kitex.Node {
	return messageErrorFC.Props(text)
}

var messageErrorFC = kitex.FC("MessageError", func(text string) kitex.Node {
	sheet := styles.Use(newMessageStyles)

	return kitex.Span.Style(sheet.Error, kitex.Text(text))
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
