package components

import (
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type PanelStyles struct {
	Outer    style.Style
	Header   style.Style
	Title    style.Style
	Subtitle style.Style
	Row      style.Style
	Notice   style.Style
	Error    style.Style
}

func NewPanelStyles(s *theme.Scheme) PanelStyles {
	common := styles.NewCommon(s)

	return PanelStyles{
		Outer: common.Panel,
		Header: common.Row.
			Display(style.DisplayFlex).
			Gap(0, 1).
			MarginBottom(1),
		Title:    common.Title,
		Subtitle: common.Muted,
		Row:      common.Row,
		Notice: common.Secondary.
			WhiteSpace(style.WhiteSpacePreWrap),
		Error: common.Error.
			WhiteSpace(style.WhiteSpacePreWrap),
	}
}

type PanelProps struct {
	Title      string
	Subtitle   string
	Header     kx.Node
	Notice     string
	Error      string
	Bindings   []KeyBinding
	OuterStyle *style.Style
}

var Panel = kx.FCC("Panel", func(props PanelProps, children ...kx.Node) kx.Node {
	st := styles.Use(NewPanelStyles)

	outer := st.Outer
	if props.OuterStyle != nil {
		outer = *props.OuterStyle
	}

	header := props.Header
	if header == nil {
		header = kx.If(props.Title != "" || props.Subtitle != "", func() kx.Node {
			return term.Box.Style(st.Header,
				kx.If(props.Title != "", func() kx.Node {
					return term.Span.Style(st.Title, kx.Text(props.Title))
				}),
				kx.If(props.Subtitle != "", func() kx.Node {
					return term.Span.Style(st.Subtitle, kx.Text(props.Subtitle))
				}),
			)
		})
	}

	return term.Box.Style(outer,
		header,
		kx.Fragment(children...),
		kx.If(props.Notice != "", func() kx.Node {
			return term.Box.Style(st.Row,
				term.Span.Style(st.Notice, kx.Text(props.Notice)),
			)
		}),
		kx.If(props.Error != "", func() kx.Node {
			return term.Box.Style(st.Row,
				term.Span.Style(st.Error, kx.Text(props.Error)),
			)
		}),
		kx.If(len(props.Bindings) > 0, func() kx.Node {
			return KeyboardHint.Props(KeyboardHintProps{
				Bindings: props.Bindings,
			})
		}),
	)
})
