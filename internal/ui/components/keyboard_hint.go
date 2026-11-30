package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// KeyBinding represents a single keyboard shortcut and its action description.
type KeyBinding struct {
	Key   string
	Label string
}

// KeyboardHintProps defines the properties for the KeyboardHint component.
type KeyboardHintProps struct {
	Bindings []KeyBinding
}

// KeyboardHint renders a "Keyboard: <key> <label>  ..." bar with keys
// highlighted in the primary icon color, wrapping whole key/label pairs onto
// continuation lines aligned after the "Keyboard: " gutter on narrow screens.
func KeyboardHint(props KeyboardHintProps) kitex.Node {
	return keyboardHintFC.Props(props)
}

var keyboardHintFC = kitex.FC("KeyboardHint", func(props KeyboardHintProps) kitex.Node {
	sheet := styles.Use(newKeyboardHintStyles)

	if len(props.Bindings) == 0 {
		return nil
	}

	return kitex.Box.Style(sheet.Bar,
		kitex.Span.Style(sheet.Prefix, kitex.Text("Keyboard: ")),
		kitex.Box.Style(sheet.Items,
			kitex.Map(props.Bindings, func(b KeyBinding, _ int) kitex.Node {
				return kitex.Box.Style(sheet.Pair,
					kitex.Span.Style(sheet.Key, kitex.Text(b.Key)),
					kitex.If(b.Label != "", func() kitex.Node {
						return kitex.Span.Style(sheet.Label, kitex.Textf(" %s", b.Label))
					}),
				)
			}),
		),
	)
})

type keyboardHintStyles struct {
	Bar    style.Style
	Items  style.Style
	Pair   style.Style
	Key    style.Style
	Label  style.Style
	Prefix style.Style
}

func newKeyboardHintStyles(s *theme.Scheme) keyboardHintStyles {
	common := styles.NewCommon(s)

	return keyboardHintStyles{
		Bar: common.Row.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			MarginTop(1),
		Items: common.Row.
			Display(style.DisplayFlex).
			Flex(1).
			MinWidth(style.Cells(0)).
			FlexWrap(style.FlexWrapOn).
			Gap(0, 2),
		Pair: common.Row.
			Display(style.DisplayFlex).
			Flex(0, 0),
		Key: style.S().
			Bold(true).
			WhiteSpace(style.WhiteSpacePre).
			Foreground(s.Color.Icon.Primary),
		Label: common.Secondary.WhiteSpace(style.WhiteSpacePre),
		Prefix: common.Muted.
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre),
	}
}
