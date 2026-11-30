package components

import (
	"cmp"
	"fmt"
	"image/color"
	"math"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"

	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

var retryCountdown = trail.FC("DaemonRetryCountdown", func(conn store.DaemonConnectionState) trail.Node {
	now, setNow := kitex.UseState(time.Now())
	kitex.UseInterval(func() {
		setNow(time.Now())
	}, 500*time.Millisecond, []any{})

	seconds := max(0, int(math.Ceil(conn.NextRetry.Sub(now()).Seconds())))

	return trail.Text(fmt.Sprintf("Retrying in %ds (attempt %d) · or run /daemon restart", seconds, conn.Attempt))
})

// DaemonAlert renders a non-blocking alert banner above the composer when the background Brain Daemon
// is disconnected or restarting.
var DaemonAlert = trail.SimpleFC("DaemonAlert", func() trail.Node {
	conn := store.UseDaemonConnection()
	scheme := theme.UseTheme()

	if store.UseHasActiveSlot() {
		return nil
	}

	var borderColor color.Color
	var line1Text string
	var line1Color color.Color
	var line2Text string

	var detail trail.Node

	switch conn.Status {
	case store.DaemonDisconnected:
		borderColor = scheme.Color.Border.Error
		line1Text = "⚠ Brain Daemon is offline"
		line1Color = scheme.Color.Text.Error

		switch {
		case !conn.NextRetry.IsZero():
			detail = retryCountdown(conn)
		case conn.Attempt > 0:
			line2Text = fmt.Sprintf("Checking daemon connection (attempt %d)...", conn.Attempt)
		default:
			line2Text = "Waiting to reconnect automatically, or run /daemon restart"
		}
	case store.DaemonRestarting:
		borderColor = scheme.Color.Border.Warning
		line1Text = "↻ Restarting Brain Daemon..."
		line1Color = scheme.Color.Text.Warning
		line2Text = cmp.Or(conn.Detail, "Spawning background process and syncing session state")
	default:
		return nil
	}

	border := style.SingleBorder().Top(false).Bottom(false).Right(false).Left(true).Color(borderColor)
	containerStyle := style.S().
		Border(border).
		PaddingLeft(1).
		MarginBottom(1).
		Display(style.DisplayFlex).
		FlexDirection(style.FlexColumn).
		Width(style.Percent(100))

	headerStyle := style.S().
		Display(style.DisplayFlex).
		FlexDirection(style.FlexRow).
		Width(style.Percent(100)).
		WhiteSpace(style.WhiteSpaceNoWrap)

	return trail.Box(trail.BoxProps{
		Style: containerStyle,
	},
		trail.Box(trail.BoxProps{Style: headerStyle},
			trail.Span(trail.SpanProps{
				Style: style.S().Bold(true).WhiteSpace(style.WhiteSpacePre).Foreground(line1Color),
			}, trail.Text(line1Text)),
		),
		trail.Box(trail.BoxProps{Style: headerStyle},
			trail.Span(trail.SpanProps{
				Style: style.S().Foreground(scheme.Color.Text.Secondary),
			}, trail.Text(line2Text), detail),
		),
	)
})
