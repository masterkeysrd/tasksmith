package components

import (
	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/element"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type FeedbackInputStyles struct {
	Input style.Style
}

func NewFeedbackInputStyles(s *theme.Scheme) FeedbackInputStyles {
	c := styles.NewCommon(s)

	return FeedbackInputStyles{
		Input: c.Primary.
			Flex(1, 1).
			MinWidth(style.Cells(0)).
			Height(style.Content).
			MinHeight(style.Cells(1)).
			Scrollbar(style.Scrollbar{Y: style.Some(false)}),
	}
}

// FeedbackInputProps defines the properties for the multi-line feedback input.
type FeedbackInputProps struct {
	Ref           kx.Ref[dom.Element]
	Value         string
	OnValueChange func(value string)
	OnSubmit      func()
	OnCancel      func()
}

// FeedbackInput is a wrapping text area that grows with its content. Enter
// submits, Shift+Enter or Alt+Enter inserts a newline, and Esc cancels.
var FeedbackInput = kx.FC("FeedbackInput", func(props FeedbackInputProps) kx.Node {
	sheet := styles.Use(NewFeedbackInputStyles)

	insertNewline := func() {
		input, ok := props.Ref.Current.(*element.TextAreaElement)
		if !ok {
			return
		}

		start, end := input.SelectionRange()
		next := props.Value[:start] + "\n" + props.Value[end:]

		input.SetValue(next)
		input.SetSelectionRange(start+1, start+1)
		props.OnValueChange(next)
	}

	return ui.TextArea(ui.TextAreaProps{
		Ref:           props.Ref,
		Value:         props.Value,
		Style:         sheet.Input,
		OnValueChange: props.OnValueChange,
		OnKeyDownCapture: func(ke *event.KeyEvent) {
			switch {
			case ke.MatchString("shift+enter", "alt+enter"):
				ke.PreventDefault()
				ke.StopPropagation()
				insertNewline()
			case ke.MatchString("enter"):
				ke.PreventDefault()
				ke.StopPropagation()
				props.OnSubmit()
			case ke.MatchString("esc", "escape"):
				ke.PreventDefault()
				ke.StopPropagation()
				props.OnCancel()
			}
		},
	})
})
