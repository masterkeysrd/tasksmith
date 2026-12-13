package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type QueueStyles struct {
	Container style.Style
	Row       style.Style
	Prefix    style.Style
	Text      style.Style
}

func NewQueueStyles(s *theme.Scheme) QueueStyles {
	c := styles.NewCommon(s)
	text := style.S().Foreground(s.Color.Transcript.QueuedText)

	return QueueStyles{
		Container: c.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MarginBottom(1),
		Row: c.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			Foreground(s.Color.Transcript.QueuedText),
		Prefix: text.
			Bold(true).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		Text: text,
	}
}

// Queue renders the list of queued user messages and commands pending execution.
var Queue = kx.FC("Queue", func(_ kx.NoProps) kx.Node {
	sheet := styles.Use(NewQueueStyles)

	items := state.UseStream(state.StreamState.SelectQueue)
	if len(items) == 0 {
		return nil
	}

	rows := make([]kx.Node, 0, len(items))
	for _, item := range items {
		if item.Kind == api.QueueKindTask || item.Kind == api.QueueKindSubagent {
			continue
		}

		txt := queueItemText(item)
		if txt == "" {
			continue
		}

		prefix := "> "
		if item.Kind == api.QueueKindCommand {
			prefix = "! "
		}

		rows = append(rows, term.Box(term.BoxProps{
			Style: sheet.Row,
			Key:   item.ID,
		},
			term.Span.Style(sheet.Prefix, kx.Text(prefix)),
			term.Span.Style(sheet.Text, kx.Text(txt)),
		))
	}

	if len(rows) == 0 {
		return nil
	}

	return term.Box.Style(
		sheet.Container, rows...)
})

func queueItemText(item api.QueueItem) string {
	switch item.Kind {
	case api.QueueKindMessage:
		if item.Message == nil {
			return ""
		}
		var sb strings.Builder

		for _, b := range item.Message.Content {
			if b.Text != "" {
				sb.WriteString(b.Text)
			}
		}

		return sb.String()
	case api.QueueKindCommand:
		return item.Command
	case api.QueueKindCompact:
		if item.Compact != nil {
			return item.Compact.Focus
		}

		return ""
	default:
		return ""
	}
}
