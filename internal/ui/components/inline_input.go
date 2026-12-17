package components

import (
	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// InlineInputStyles holds themed styles for [InlineInput].
type InlineInputStyles struct {
	Outer  style.Style
	Label  style.Style
	Row    style.Style
	Prompt style.Style
	Input  style.Style
	Helper style.Style
	Error  style.Style
}

// NewInlineInputStyles constructs [InlineInputStyles] from the active theme scheme.
func NewInlineInputStyles(s *theme.Scheme) InlineInputStyles {
	common := styles.NewCommon(s)
	primary := style.S().
		Foreground(s.Color.Icon.Primary).
		Bold(true).
		WhiteSpace(style.WhiteSpacePre)

	return InlineInputStyles{
		Outer: common.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)),
		Label: primary,
		Row: common.Row.
			Display(style.DisplayFlex).
			AlignItems(style.AlignCenter).
			Width(style.Pct(100)),
		Prompt: primary,
		Input: style.S().
			Flex(1).
			MinWidth(style.Cells(0)),
		Helper: common.Muted.WhiteSpace(style.WhiteSpacePreWrap),
		Error:  common.Error.WhiteSpace(style.WhiteSpacePreWrap),
	}
}

// InlineInputProps defines the properties for the [InlineInput] component.
type InlineInputProps struct {
	Label       string
	Value       string
	Placeholder string
	Helper      string
	Error       string
	Width       int
	Password    bool
	Disabled    bool
	OnChange    func(string)
	OnSubmit    func(string)
	OnCancel    func()
}

// InlineInput renders a focused single-line editor prompt with label, helper
// text, inline validation error, and Enter/Esc submit/cancel handling.
var InlineInput = kx.FC("InlineInput", func(props InlineInputProps) kx.Node {
	sheet := styles.Use(NewInlineInputStyles)
	draft, setDraft := kx.UseState(props.Value)
	inputRef := kx.UseRef[dom.Element](nil)

	trail.UseFocus(inputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  !props.Disabled,
	})

	val := draft()
	if props.OnChange != nil {
		val = props.Value
	}

	liveRef := kx.UseRef(val)
	liveRef.Current = val

	outer := sheet.Outer
	if props.Width > 0 {
		outer = outer.MaxWidth(style.Cells(props.Width))
	}

	return term.Box.Style(
		outer,
		kx.If(props.Label != "", func() kx.Node {
			return term.Box(term.BoxProps{}, term.Span.Style(sheet.Label, kx.Text(props.Label)))
		}),
		term.Box.Style(
			sheet.Row,
			term.Span.Style(sheet.Prompt, kx.Text("❯ ")),
			term.Input(term.InputProps{
				Ref:              inputRef,
				Value:            val,
				Placeholder:      props.Placeholder,
				PlaceholderStyle: sheet.Helper,
				Password:         props.Password,
				Style:            sheet.Input,
				OnValueChange: func(next string) {
					if props.Disabled {
						return
					}

					liveRef.Current = next

					if props.OnChange != nil {
						props.OnChange(next)
						return
					}

					setDraft(next)
				},
				OnKeyDown: func(ke *event.KeyEvent) {
					if props.Disabled {
						return
					}

					switch {
					case ke.MatchString("enter"):
						ke.PreventDefault()
						ke.StopPropagation()

						if props.OnSubmit != nil {
							props.OnSubmit(liveRef.Current)
						}
					case ke.MatchString("esc", "escape"):
						ke.PreventDefault()
						ke.StopPropagation()

						if props.OnCancel != nil {
							props.OnCancel()
						}
					}
				},
			}),
		),
		kx.If(props.Error != "", func() kx.Node {
			return term.Box(term.BoxProps{}, term.Span.Style(sheet.Error, kx.Text(props.Error)))
		}),
		kx.If(props.Helper != "", func() kx.Node {
			return term.Box(term.BoxProps{}, term.Span.Style(sheet.Helper, kx.Text(props.Helper)))
		}),
	)
})

// InlineInputBindings returns the standard keyboard hint bindings for an active [InlineInput].
func InlineInputBindings() []KeyBinding {
	return []KeyBinding{
		{Key: "enter", Label: "Save"},
		{Key: "esc", Label: "Cancel"},
	}
}
