package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type QueueStyles struct {
	Container style.Style
	Row       style.Style
	Prefix    style.Style
	Text      style.Style
	Meta      style.Style
	Hint      style.Style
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
			Foreground(s.Color.Transcript.QueuedText).
			Hover(style.S().Background(styles.HoverBackground(s))),
		Prefix: text.
			Bold(true).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		Text: text,
		Meta: c.Muted,
		Hint: c.Muted,
	}
}

type QueueRowProps struct {
	Item     api.QueueItem
	OnRecall func()
}

var QueueRow = kx.FC("QueueRow", func(props QueueRowProps) kx.Node {
	sheet := styles.Use(NewQueueStyles)
	item := props.Item

	prefix := "> "
	if item.Kind == api.QueueKindCommand {
		prefix = "! "
	}

	txt := queueItemDisplayText(item)
	attBadge := queueAttachmentBadge(item.Attachments)

	return ui.Box(
		ui.BoxProps{
			Style: sheet.Row,
			Key:   item.ID,
			OnClick: func(ev *event.MouseEvent) {
				if ev.Button == event.ButtonLeft && props.OnRecall != nil {
					props.OnRecall()
				}
			},
		},
		ui.Span.Style(sheet.Prefix, kx.Text(prefix)),
		kx.If(txt != "", func() kx.Node {
			return ui.Span.Style(sheet.Text, kx.Text(txt))
		}),
		kx.If(attBadge != "", func() kx.Node {
			return ui.Span.Style(sheet.Meta, kx.Text(attBadge))
		}),
	)
})

// Queue renders the list of queued user messages and commands pending execution.
var Queue = kx.FC("Queue", func(_ kx.NoProps) kx.Node {
	sheet := styles.Use(NewQueueStyles)
	st := controller.Use()
	items := state.UseStream(state.StreamState.SelectQueue)

	visible := filterVisibleQueueItems(items)
	useNotifyTranscriptResize(len(visible))

	if len(visible) == 0 {
		return nil
	}

	recall := func() {
		if st != nil {
			st.RecallQueuedItems()
		}
	}

	onMouseDown, onMouseMove, onMouseUp := useKeepComposerFocus(false)

	return ui.Box(
		ui.BoxProps{
			Style:       sheet.Container,
			OnMouseDown: onMouseDown,
			OnMouseMove: onMouseMove,
			OnMouseUp:   onMouseUp,
		},
		kx.Map(visible, func(item api.QueueItem, _ int) kx.Node {
			return QueueRow.Props(QueueRowProps{Item: item, OnRecall: recall})
		}),
		ui.Box(ui.BoxProps{
			OnClick: func(ev *event.MouseEvent) {
				if ev.Button == event.ButtonLeft {
					recall()
				}
			},
		}, ui.Span.Style(sheet.Hint, kx.Text("↑ edit queued"))),
	)
})

func filterVisibleQueueItems(items []api.QueueItem) []api.QueueItem {
	var out []api.QueueItem

	for _, item := range items {
		if item.Kind != api.QueueKindMessage && item.Kind != api.QueueKindCommand {
			continue
		}

		if queueItemDisplayText(item) == "" && len(item.Attachments) == 0 {
			continue
		}

		out = append(out, item)
	}

	return out
}

func queueAttachmentBadge(atts []api.Attachment) string {
	switch len(atts) {
	case 0:
		return ""
	case 1:
		return " [1 attachment]"
	default:
		return fmt.Sprintf(" [%d attachments]", len(atts))
	}
}

func queueItemDisplayText(item api.QueueItem) string {
	if item.Kind == api.QueueKindMessage && item.Prompt != "" {
		return item.Prompt
	}

	return queueItemText(item)
}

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
