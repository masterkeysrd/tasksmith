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

var Message = MessageView.Props

var MessageView = kitex.FC("MessageView", func(props MessageProps) kitex.Node {
	sheet := styles.Use(newMessageStyles)
	message := props.Message
	var row, prefixStyle style.Style
	var prefix string

	switch message.Role {
	case api.RoleUser:
		row, prefixStyle, prefix = sheet.UserRow, sheet.UserPrefix, "> "
	case api.RoleSystem:
		row, prefixStyle, prefix = sheet.SystemRow, sheet.Prefix, "[system] "
	case api.RoleAssistant, api.RoleTool:
		row = sheet.Body
	default:
		return kitex.Span.Style(sheet.Error, kitex.Textf("Unable to render message: unsupported role %q", message.Role))
	}

	parts := messageParts(message, sheet)
	if len(parts) == 0 {
		return nil
	}

	box := kitex.BoxProps{Key: message.ID, Style: row}
	if prefix == "" {
		return kitex.Box(box, parts...)
	}

	return kitex.Box(box,
		kitex.Span.Style(prefixStyle, kitex.Text(prefix)),
		kitex.Box.Style(sheet.Parts, parts...),
	)
})

func messageParts(message state.Message, sheet *messageStyles) []kitex.Node {
	parts := make([]kitex.Node, 0, len(message.Parts))
	for _, part := range message.Parts {
		var node kitex.Node

		switch part.Type {
		case state.PartText:
			hasCitations := message.Role != api.RoleUser &&
				message.Role != api.RoleSystem &&
				len(api.UniqueCitations(part.Text.Annotations)) > 0
			if strings.TrimSpace(part.Text.Text) == "" && !hasCitations {
				continue
			}

			switch message.Role {
			case api.RoleUser:
				text := part.Text.Text
				switch {
				case strings.Contains(text, "<embedded_skill"):
					skillName := extractEmbeddedSkillName(text)
					cmdText := extractEmbeddedSkillCommand(text)
					node = kitex.Box(kitex.BoxProps{Key: part.ID, Style: sheet.SkillRow},
						kitex.Span.Style(sheet.SkillCommand, kitex.Text(cmdText+" ")),
						kitex.Span.Style(
							sheet.SkillLabel,
							kitex.Textf("[Skill: %s]", skillName)),
					)
				case len(message.Attachments) > 0:
					markdown := uicomponents.Markdown(uicomponents.MarkdownProps{
						Source:      text,
						Attachments: message.Attachments,
						Style:       sheet.UserText,
					})
					node = kitex.Box(kitex.BoxProps{Key: part.ID, Style: sheet.Part}, markdown)
				default:
					node = kitex.Span(kitex.SpanProps{Key: part.ID, Style: sheet.UserText}, kitex.Text(part.Text.Text))
				}
			case api.RoleSystem:
				node = kitex.Span(kitex.SpanProps{Key: part.ID, Style: sheet.SystemText},
					kitex.Text(part.Text.Text))
			default:
				node = MessageText(MessageTextProps{
					Key:         part.ID,
					Text:        part.Text.Text,
					Annotations: part.Text.Annotations,
				})
				if !hasCitations {
					node = kitex.Box(kitex.BoxProps{Key: part.ID, Style: sheet.Part}, node)
				}
			}
		case state.PartThought:
			if strings.TrimSpace(part.Thought.Text) == "" {
				continue
			}
			node = MessageThought.Props(MessageThoughtProps{
				Key:       part.ID,
				Text:      part.Thought.Text,
				Streaming: part.Thought.Streaming,
			})
		case state.PartTool:
			node = MessageTool(MessageToolProps{
				Key:  part.ID,
				Tool: *part.Tool,
			})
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
			node = kitex.Box(kitex.BoxProps{Key: part.ID, Style: sheet.Media},
				icon.FileIcon(icon.FileIconProps{Path: part.Media.Media.DisplayName}),
				kitex.Span.Style(sheet.MediaLabel, kitex.Text(label)),
			)
		default:
			node = kitex.Span(kitex.SpanProps{Key: part.ID, Style: sheet.Error},
				kitex.Textf("Unable to render message part: unsupported type %q", part.Type))
		}
		parts = append(parts, node)
	}

	return parts
}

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
