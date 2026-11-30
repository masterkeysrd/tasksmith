package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type PanelProps struct {
	Title      string
	Subtitle   string
	Header     kitex.Node
	Notice     string
	Error      string
	Bindings   []KeyBinding
	OuterStyle *style.Style
}

type panelStyles struct {
	Outer    style.Style
	Header   style.Style
	Title    style.Style
	Subtitle style.Style
	Row      style.Style
	Notice   style.Style
	Error    style.Style
}

func newPanelStyles(s *theme.Scheme) panelStyles {
	common := styles.NewCommon(s)

	return panelStyles{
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

func Panel(props PanelProps, children ...kitex.Node) kitex.Node {
	return panelFC.Props(props, children...)
}

var panelFC = kitex.FCC("Panel", func(props PanelProps, children ...kitex.Node) kitex.Node {
	st := styles.Use(newPanelStyles)

	outer := st.Outer
	if props.OuterStyle != nil {
		outer = *props.OuterStyle
	}

	header := props.Header
	if header == nil {
		header = kitex.If(props.Title != "" || props.Subtitle != "", func() kitex.Node {
			return kitex.Box.Style(st.Header,
				kitex.If(props.Title != "", func() kitex.Node {
					return kitex.Span.Style(st.Title, kitex.Text(props.Title))
				}),
				kitex.If(props.Subtitle != "", func() kitex.Node {
					return kitex.Span.Style(st.Subtitle, kitex.Text(props.Subtitle))
				}),
			)
		})
	}

	return kitex.Box.Style(outer,
		header,
		kitex.Fragment(children...),
		kitex.If(props.Notice != "", func() kitex.Node {
			return kitex.Box.Style(st.Row,
				kitex.Span.Style(st.Notice, kitex.Text(props.Notice)),
			)
		}),
		kitex.If(props.Error != "", func() kitex.Node {
			return kitex.Box.Style(st.Row,
				kitex.Span.Style(st.Error, kitex.Text(props.Error)),
			)
		}),
		kitex.If(len(props.Bindings) > 0, func() kitex.Node {
			return KeyboardHint(KeyboardHintProps{Bindings: props.Bindings})
		}),
	)
})
