package components

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type SpinnerStyles struct {
	Thinking, Generating, Executing, Label, Stats style.Style
}

func NewSpinnerStyles(s *theme.Scheme) SpinnerStyles {
	common := styles.NewCommon(s)
	glyph := style.S().Bold(true)

	return SpinnerStyles{
		Thinking:   glyph.Foreground(s.Color.Agent.Thinking),
		Generating: glyph.Foreground(s.Color.Agent.Generating),
		Executing:  glyph.Foreground(s.Color.Agent.Executing),
		Label:      common.Secondary,
		Stats:      common.Muted,
	}
}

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

var Spinner = kx.FC("Spinner", func(props SpinnerProps) kx.Node {
	sheet := styles.Use(NewSpinnerStyles)
	frame, setFrame := kx.UseState(0)

	kx.UseInterval(func() {
		setFrame.Update(func(frame int) int { return (frame + 1) % len(SpinnerFrames) })
	}, 80*time.Millisecond)

	var (
		glyph    style.Style
		baseVerb string
	)

	switch props.Status {
	case api.StatusCompacting:
		glyph = sheet.Thinking
		baseVerb = "Compacting"
	case api.StatusGenerating:
		glyph = sheet.Generating
		baseVerb = "Generating"
	case api.StatusExecuting:
		glyph = sheet.Executing
		baseVerb = "Executing"
	default:
		glyph = sheet.Thinking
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

	children := []kx.Node{
		term.Span.Style(
			glyph, kx.Text(frameGlyph+" ")),
		term.Span.Style(
			sheet.Label, kx.Text(text)),
	}
	if stats := SpinnerStats(props.StartedAt, props.Input, props.Output, time.Now()); stats != "" {
		children = append(children, term.Span.Style(
			sheet.Stats, kx.Text("  "+stats)))
	}

	return term.Box(term.BoxProps{}, children...)
})

// SpinnerFrames defines the braille spinner glyph animation cycle.
var SpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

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
