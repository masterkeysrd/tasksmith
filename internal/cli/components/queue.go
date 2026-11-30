package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// Queue renders the list of queued user messages and commands pending execution.
var Queue = kitex.FC("Queue", func(_ kitex.NoProps) kitex.Node {
	sheet := styles.Use(newQueueStyles)

	queuePtr := store.UseStream(func(s store.StreamState) *[]api.QueueItem {
		return s.Queue
	})
	if queuePtr == nil || len(*queuePtr) == 0 {
		return nil
	}
	items := *queuePtr

	rows := make([]kitex.Node, 0, len(items))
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

		rows = append(rows, kitex.Box(kitex.BoxProps{
			Style: sheet.row,
			Key:   item.ID,
		},
			kitex.Span.Style(sheet.prefix, kitex.Text(prefix)),
			kitex.Span.Style(sheet.text, kitex.Text(txt)),
		))
	}

	if len(rows) == 0 {
		return nil
	}

	return kitex.Box.Style(
		sheet.container, rows...)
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

type queueStyles struct {
	container style.Style
	row       style.Style
	prefix    style.Style
	text      style.Style
}

func newQueueStyles(s *theme.Scheme) queueStyles {
	c := styles.NewCommon(s)
	text := style.S().Foreground(s.Color.Transcript.QueuedText)

	return queueStyles{
		container: c.Column.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			MarginBottom(1),
		row: c.Row.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			Foreground(s.Color.Transcript.QueuedText),
		prefix: text.
			Bold(true).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		text: text,
	}
}
