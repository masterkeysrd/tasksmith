package components

import (
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type MessageStyles struct {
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

func NewMessageStyles(s *theme.Scheme) *MessageStyles {
	common := styles.NewCommon(s)
	body := style.S().
		Display(style.DisplayFlex).
		FlexDirection(style.FlexColumn).
		Width(style.Pct(100)).
		MaxWidth(style.Pct(100)).
		MinWidth(style.Cells(0)).
		MarginBottom(1)

	return &MessageStyles{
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
			AlignItems(style.AlignCenter),
		MediaLabel: common.Title.
			MinWidth(style.Cells(0)).
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Part: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Width(style.Pct(100)).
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

var Message = kx.FC("Message", func(props MessageProps) kx.Node {
	sheet := styles.Use(NewMessageStyles)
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
		return ui.Span.Style(sheet.Error, kx.Textf("Unable to render message: unsupported role %q", message.Role))
	}

	parts := messageParts(message, sheet)
	if len(parts) == 0 {
		return nil
	}

	box := ui.BoxProps{Key: message.ID, Style: row}
	if prefix == "" {
		return ui.Box(box, parts...)
	}

	return ui.Box(box,
		ui.Span.Style(prefixStyle, kx.Text(prefix)),
		ui.Box.Style(sheet.Parts, parts...),
	)
})

func messageParts(message state.Message, sheet *MessageStyles) []kx.Node {
	parts := make([]kx.Node, 0, len(message.Parts))
	for _, part := range message.Parts {
		var node kx.Node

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
					node = ui.Box(ui.BoxProps{Key: part.ID, Style: sheet.SkillRow},
						ui.Span.Style(sheet.SkillCommand, kx.Text(cmdText+" ")),
						ui.Span.Style(
							sheet.SkillLabel,
							kx.Textf("[Skill: %s]", skillName)),
					)
				case len(message.Attachments) > 0:
					markdown := uicomponents.Markdown.Props(uicomponents.MarkdownProps{
						Source:      text,
						Attachments: message.Attachments,
						Style:       sheet.UserText,
					})
					node = ui.Box(ui.BoxProps{Key: part.ID, Style: sheet.Part}, markdown)
				default:
					node = ui.Span(ui.SpanProps{Key: part.ID, Style: sheet.UserText}, kx.Text(part.Text.Text))
				}
			case api.RoleSystem:
				node = ui.Span(ui.SpanProps{Key: part.ID, Style: sheet.SystemText},
					kx.Text(part.Text.Text))
			default:
				node = MessageText(MessageTextProps{
					Key:         part.ID,
					Text:        part.Text.Text,
					Annotations: part.Text.Annotations,
				})
				if !hasCitations {
					node = ui.Box(ui.BoxProps{Key: part.ID, Style: sheet.Part}, node)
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

			media := part.Media.Media
			if image, ok := format.GeneratedImageOf(api.Block{Type: part.Media.BlockType, Media: &media}); ok {
				image.Path = format.ShortenHomePath(image.Path)
				savedLine := image.SavedLine()
				iconPath := image.Name

				if iconPath == "" {
					iconPath = "image.png"
				}

				node = ui.Box(ui.BoxProps{Key: part.ID, Style: sheet.Part},
					ui.Span.Style(sheet.MediaLabel, kx.Text("● "+image.Header())),
					kx.If(savedLine != "", func() kx.Node {
						return ui.Box.Style(sheet.Media,
							ui.Span.Style(sheet.SystemText, kx.Text("  ⎿ ")),
							icon.FileIcon.Props(icon.FileIconProps{Path: iconPath}),
							ui.Span.Style(sheet.SystemText, kx.Text("  "+savedLine)),
						)
					}),
				)

				break
			}

			label := mediaPartLabel(*part.Media)

			node = ui.Box(ui.BoxProps{Key: part.ID, Style: sheet.Part},
				ui.Box.Style(sheet.Media,
					icon.FileIcon.Props(icon.FileIconProps{Path: media.DisplayName}),
					ui.Span.Style(sheet.MediaLabel, kx.Text(" "+label)),
				),
				kx.If(part.Media.BlockType == api.BlockAudio && media.Transcript != "", func() kx.Node {
					return ui.Span.Style(sheet.SystemText, kx.Text(media.Transcript))
				}),
			)
		default:
			node = ui.Span(ui.SpanProps{Key: part.ID, Style: sheet.Error},
				kx.Textf("Unable to render message part: unsupported type %q", part.Type))
		}
		parts = append(parts, node)
	}

	return parts
}

// mediaPartLabel describes a non-generated media part for the transcript.
func mediaPartLabel(part state.MediaPart) string {
	media := part.Media

	label := media.DisplayName
	if label == "" {
		label = string(part.BlockType)
	}

	if media.MIMEType != "" {
		meta := media.MIMEType
		if media.ByteSize > 0 {
			meta += ", " + format.Bytes(media.ByteSize)
		}

		label = fmt.Sprintf("%s (%s)", label, meta)
	}

	if media.Thought {
		label = "thought " + label
	}

	return label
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
