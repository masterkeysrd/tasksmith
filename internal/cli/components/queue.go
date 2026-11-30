package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// Queue renders the list of queued user messages and commands pending execution.
var Queue = kitex.FC("Queue", func(_ kitex.NoProps) kitex.Node {
	queuePtr := store.UseStream(func(s store.StreamState) *[]api.QueueItem {
		return s.Queue
	})
	if queuePtr == nil || len(*queuePtr) == 0 {
		return nil
	}
	items := *queuePtr

	scheme := theme.UseTheme()
	queuedColor := scheme.Color.Transcript.QueuedText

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

		rowStyle := style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			Width(style.Percent(100)).
			Foreground(queuedColor)

		prefixStyle := style.S().
			Bold(true).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0).
			Foreground(queuedColor)

		textStyle := style.S().
			Foreground(queuedColor)

		rows = append(rows, kitex.Box(kitex.BoxProps{
			Style: rowStyle,
			Key:   item.ID,
		},
			kitex.Span.Style(prefixStyle, kitex.Text(prefix)),
			kitex.Span.Style(textStyle, kitex.Text(txt)),
		))
	}

	if len(rows) == 0 {
		return nil
	}

	return kitex.Box.Style(
		style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)).
			MarginBottom(1), rows...)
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
