package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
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

type BadgeProps struct {
	Icon  string
	Label string
	Tone  Tone
}

func Badge(props BadgeProps) kitex.Node {
	return badgeFC.Props(props)
}

var badgeFC = kitex.FC("Badge", func(props BadgeProps) kitex.Node {
	s := styles.UseCommon()

	return kitex.Span.Style(props.Tone.textStyle(s),
		kitex.Text(strings.TrimSpace(props.Icon+" "+props.Label)),
	)
})
