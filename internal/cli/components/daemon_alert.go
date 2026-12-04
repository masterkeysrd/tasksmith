package components

import (
	"cmp"
	"fmt"
	"math"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func retryCountdown(conn state.DaemonConnectionState) kitex.Node {
	return retryCountdownFC.Props(conn)
}

var retryCountdownFC = kitex.FC("DaemonRetryCountdown", func(conn state.DaemonConnectionState) kitex.Node {
	now, setNow := kitex.UseStateFunc(time.Now)
	kitex.UseInterval(func() {
		setNow(time.Now())
	}, 500*time.Millisecond)

	seconds := max(0, int(math.Ceil(conn.NextRetry.Sub(now()).Seconds())))

	return kitex.Textf("Retrying in %ds (attempt %d) · or run /daemon restart", seconds, conn.Attempt)
})

// DaemonAlert renders a non-blocking alert banner above the composer when the background Brain Daemon
// is disconnected or restarting.
var DaemonAlert = kitex.FC("DaemonAlert", func(_ kitex.NoProps) kitex.Node {
	conn := state.UseDaemonConnection()
	sheet := styles.Use(newDaemonAlertStyles)

	if state.UseHasActiveSlot() {
		return nil
	}

	var container style.Style
	var line1Text string
	var title style.Style
	var line2Text string

	var detail kitex.Node

	switch conn.Status {
	case state.DaemonDisconnected:
		container = sheet.offline
		line1Text = "⚠ Brain Daemon is offline"
		title = sheet.errorTitle

		switch {
		case !conn.NextRetry.IsZero():
			detail = retryCountdown(conn)
		case conn.Attempt > 0:
			line2Text = fmt.Sprintf("Checking daemon connection (attempt %d)...", conn.Attempt)
		default:
			line2Text = "Waiting to reconnect automatically, or run /daemon restart"
		}
	case state.DaemonRestarting:
		container = sheet.restarting
		line1Text = "↻ Restarting Brain Daemon..."
		title = sheet.warningTitle
		line2Text = cmp.Or(conn.Detail, "Spawning background process and syncing session state")
	default:
		return nil
	}

	return kitex.Box.Style(
		container,
		kitex.Box.Style(sheet.header,
			kitex.Span.Style(
				title, kitex.Text(line1Text)),
		),
		kitex.Box.Style(sheet.header,
			kitex.Span.Style(
				sheet.detail, kitex.Text(line2Text), detail),
		),
	)
})

type daemonAlertStyles struct {
	offline      style.Style
	restarting   style.Style
	header       style.Style
	errorTitle   style.Style
	warningTitle style.Style
	detail       style.Style
}

func newDaemonAlertStyles(s *theme.Scheme) daemonAlertStyles {
	c := styles.NewCommon(s)
	border := style.SingleBorder().
		Top(false).
		Bottom(false).
		Right(false).
		Left(true)
	container := c.Column.
		Display(style.DisplayFlex).
		Width(style.Percent(100)).
		PaddingLeft(1).
		MarginBottom(1)

	return daemonAlertStyles{
		offline:    container.Border(border.Color(s.Color.Border.Error)),
		restarting: container.Border(border.Color(s.Color.Border.Warning)),
		header: c.Row.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			WhiteSpace(style.WhiteSpaceNoWrap),
		errorTitle: c.Error.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		warningTitle: c.Warning.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		detail: c.Secondary,
	}
}
