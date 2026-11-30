package components

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// SpinnerFrames defines the braille spinner glyph animation cycle.
var SpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// SpinnerProps defines the properties for the animated thinking spinner.
type SpinnerProps struct {
	Text       string
	Status     api.SessionStatus
	ActiveText string
	// StartedAt is when the turn started; when set, the spinner shows the
	// elapsed time. Input and Output are the tokens used by the turn so far
	// and are shown with arrows when either is non-zero.
	StartedAt time.Time
	Input     int64
	Output    int64
}

// Spinner is a trail functional component rendering an animated braille spinner and status text.
func Spinner(props SpinnerProps) kitex.Node {
	return spinnerFC.Props(props)
}

type spinnerStyles struct {
	thinking, generating, executing, label, stats style.Style
}

func newSpinnerStyles(s *theme.Scheme) spinnerStyles {
	common := styles.NewCommon(s)
	glyph := style.S().Bold(true)

	return spinnerStyles{
		thinking:   glyph.Foreground(s.Color.Agent.Thinking),
		generating: glyph.Foreground(s.Color.Agent.Generating),
		executing:  glyph.Foreground(s.Color.Agent.Executing),
		label:      common.Secondary,
		stats:      common.Muted,
	}
}

var spinnerFC = kitex.FC("Spinner", func(props SpinnerProps) kitex.Node {
	sheet := styles.Use(newSpinnerStyles)
	frame, setFrame := kitex.UseState(0)

	kitex.UseInterval(func() {
		setFrame.Update(func(frame int) int { return (frame + 1) % len(SpinnerFrames) })
	}, 80*time.Millisecond)

	var (
		glyph    style.Style
		baseVerb string
	)

	switch props.Status {
	case api.StatusCompacting:
		glyph = sheet.thinking
		baseVerb = "Compacting"
	case api.StatusGenerating:
		glyph = sheet.generating
		baseVerb = "Generating"
	case api.StatusExecuting:
		glyph = sheet.executing
		baseVerb = "Executing"
	default:
		glyph = sheet.thinking
		baseVerb = "Thinking"
	}

	var defaultText string
	if props.ActiveText != "" {
		defaultText = fmt.Sprintf("%s (%s)...", baseVerb, props.ActiveText)
	} else {
		defaultText = baseVerb + "..."
	}

	frameGlyph := SpinnerFrames[frame()%len(SpinnerFrames)]
	text := cmp.Or(props.Text, defaultText)

	children := []kitex.Node{
		kitex.Span.Style(
			glyph, kitex.Text(frameGlyph+" ")),
		kitex.Span.Style(
			sheet.label, kitex.Text(text)),
	}
	if stats := SpinnerStats(props.StartedAt, props.Input, props.Output, time.Now()); stats != "" {
		children = append(children, kitex.Span.Style(
			sheet.stats, kitex.Text("  "+stats)))
	}

	return kitex.Box(kitex.BoxProps{}, children...)
})

// SpinnerStats renders the elapsed time and token counts shown next to the
// spinner, for example "(12s · ↑12.4k ↓1.8k)". input and output are the tokens
// sent and received in the turn so far, summed across its calls; they are not
// the context size. It returns "" when there is nothing to show.
func SpinnerStats(startedAt time.Time, input, output int64, now time.Time) string {
	var parts []string
	if !startedAt.IsZero() {
		parts = append(parts, format.Duration(now.Sub(startedAt).Truncate(time.Second)))
	}
	// Once the turn has started the arrows are always shown, starting at zero,
	// so the counts count up instead of appearing after the first call.
	if !startedAt.IsZero() || input > 0 || output > 0 {
		parts = append(parts, fmt.Sprintf("↑%s ↓%s", format.Tokens(int(input)), format.Tokens(int(output))))
	}

	if len(parts) == 0 {
		return ""
	}

	return "(" + strings.Join(parts, " · ") + ")"
}
