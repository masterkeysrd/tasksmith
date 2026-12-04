package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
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

	return kx.Span.Style(props.Tone.textStyle(s),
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
