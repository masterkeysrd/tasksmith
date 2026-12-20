package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
)

type Tone int

const (
	ToneDefault Tone = iota
	ToneMuted
	ToneAccent
	ToneSuccess
	ToneWarning
	ToneError
)

type BadgeProps struct {
	Icon  string
	Label string
	Tone  Tone
}

var Badge = kx.FC("Badge", func(props BadgeProps) kx.Node {
	s := styles.UseCommon()

	return ui.Span.Style(props.Tone.textStyle(s),
		kx.Text(strings.TrimSpace(props.Icon+" "+props.Label)),
	)
})

func (t Tone) textStyle(s styles.Common) style.Style {
	switch t {
	case ToneMuted:
		return s.Muted
	case ToneAccent:
		return s.Accent
	case ToneSuccess:
		return s.Success
	case ToneWarning:
		return s.Warning
	case ToneError:
		return s.Error
	default:
		return s.Primary
	}
}
