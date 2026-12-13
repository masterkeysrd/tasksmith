package components

import (
	"cmp"
	"fmt"
	"math"
	"time"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type DaemonAlertStyles struct {
	Offline      style.Style
	Restarting   style.Style
	Header       style.Style
	ErrorTitle   style.Style
	WarningTitle style.Style
	Detail       style.Style
}

func NewDaemonAlertStyles(s *theme.Scheme) DaemonAlertStyles {
	c := styles.NewCommon(s)
	border := style.SingleBorder().
		Top(false).
		Bottom(false).
		Right(false).
		Left(true)
	container := c.Column.
		Display(style.DisplayFlex).
		Width(style.Pct(100)).
		PaddingLeft(1).
		MarginBottom(1)

	return DaemonAlertStyles{
		Offline:    container.Border(border.Color(s.Color.Border.Error)),
		Restarting: container.Border(border.Color(s.Color.Border.Warning)),
		Header: c.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			WhiteSpace(style.WhiteSpaceNoWrap),
		ErrorTitle: c.Error.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		WarningTitle: c.Warning.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		Detail: c.Secondary,
	}
}

// DaemonAlert renders a non-blocking alert banner above the composer when the background Brain Daemon
// is disconnected or restarting.
var DaemonAlert = kx.FC("DaemonAlert", func(_ kx.NoProps) kx.Node {
	conn := state.UseDaemonConnection()
	sheet := styles.Use(NewDaemonAlertStyles)

	if state.UseHasActiveSlot() {
		return nil
	}

	var container style.Style
	var line1Text string
	var title style.Style
	var line2Text string

	var detail kx.Node

	switch conn.Status {
	case state.DaemonDisconnected:
		container = sheet.Offline
		line1Text = "⚠ Brain Daemon is offline"
		title = sheet.ErrorTitle

		switch {
		case !conn.NextRetry.IsZero():
			detail = RetryCountdown.Props(conn)
		case conn.Attempt > 0:
			line2Text = fmt.Sprintf("Checking daemon connection (attempt %d)...", conn.Attempt)
		default:
			line2Text = "Waiting to reconnect automatically, or run /daemon restart"
		}
	case state.DaemonRestarting:
		container = sheet.Restarting
		line1Text = "↻ Restarting Brain Daemon..."
		title = sheet.WarningTitle
		line2Text = cmp.Or(conn.Detail, "Spawning background process and syncing session state")
	default:
		return nil
	}

	return term.Box.Style(
		container,
		term.Box.Style(sheet.Header,
			term.Span.Style(
				title, kx.Text(line1Text)),
		),
		term.Box.Style(sheet.Header,
			term.Span.Style(
				sheet.Detail, kx.Text(line2Text), detail),
		),
	)
})

type RetryCountdownProps = state.DaemonConnectionState

var RetryCountdown = kx.FC("RetryCountdown", func(conn RetryCountdownProps) kx.Node {
	now, setNow := kx.UseStateFunc(time.Now)
	kx.UseInterval(func() {
		setNow(time.Now())
	}, 500*time.Millisecond)

	seconds := max(0, int(math.Ceil(conn.NextRetry.Sub(now()).Seconds())))

	return kx.Textf("Retrying in %ds (attempt %d) · or run /daemon restart", seconds, conn.Attempt)
})
