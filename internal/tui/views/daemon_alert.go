package components

import (
	"cmp"
	"fmt"
	"math"
	"time"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type DaemonAlertStyles struct {
	Header       style.Style
	ErrorTitle   style.Style
	WarningTitle style.Style
	Detail       style.Style
}

func NewDaemonAlertStyles(s *theme.Scheme) DaemonAlertStyles {
	c := styles.NewCommon(s)

	return DaemonAlertStyles{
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
	warnIcon := icon.UseGlyph(icon.WarningGlyph)

	hasSlot := state.UseHasActiveSlot()
	useNotifyTranscriptResize(hasSlot, conn.Status)

	if hasSlot {
		return nil
	}

	var tone uicomponents.Tone
	var line1Text string
	var title style.Style
	var line2Text string

	var detail kx.Node

	switch conn.Status {
	case state.DaemonDisconnected:
		tone = uicomponents.ToneError
		line1Text = warnIcon + " Brain Daemon is offline"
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
		tone = uicomponents.ToneWarning
		line1Text = "↻ Restarting Brain Daemon..."
		title = sheet.WarningTitle
		line2Text = cmp.Or(conn.Detail, "Spawning background process and syncing session state")
	default:
		return nil
	}

	return uicomponents.Alert.Props(
		uicomponents.AlertProps{
			Tone:         tone,
			MarginBottom: 1,
		},
		ui.Box.Style(sheet.Header,
			ui.Span.Style(
				title, kx.Text(line1Text)),
		),
		ui.Box.Style(sheet.Header,
			ui.Span.Style(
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
