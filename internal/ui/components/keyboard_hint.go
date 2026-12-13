package components

import (
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type KeyboardHintStyles struct {
	Bar    style.Style
	Items  style.Style
	Pair   style.Style
	Key    style.Style
	Label  style.Style
	Prefix style.Style
}

func NewKeyboardHintStyles(s *theme.Scheme) KeyboardHintStyles {
	common := styles.NewCommon(s)

	return KeyboardHintStyles{
		Bar: common.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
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
var KeyboardHint = kx.FC("KeyboardHint", func(props KeyboardHintProps) kx.Node {
	sheet := styles.Use(NewKeyboardHintStyles)

	if len(props.Bindings) == 0 {
		return nil
	}

	return term.Box.Style(sheet.Bar,
		term.Span.Style(sheet.Prefix, kx.Text("Keyboard: ")),
		term.Box.Style(sheet.Items,
			kx.Map(props.Bindings, func(b KeyBinding, _ int) kx.Node {
				return term.Box.Style(sheet.Pair,
					term.Span.Style(sheet.Key, kx.Text(b.Key)),
					kx.If(b.Label != "", func() kx.Node {
						return term.Span.Style(sheet.Label, kx.Textf(" %s", b.Label))
					}),
				)
			}),
		),
	)
})
