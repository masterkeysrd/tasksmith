package components

import (
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
)

type WarningPromptProps struct {
	Title, Message      string
	Confirm, Cancel     uicomponents.Option
	OnConfirm, OnCancel func()
}

var WarningPrompt = kx.FC("WarningPrompt", func(p WarningPromptProps) kx.Node {
	common := styles.UseCommon()

	return Picker.Props(PickerProps{
		Title: p.Title,
		Header: ui.Box.Style(common.Column.MarginBottom(1),
			ui.Span.Style(common.Warning.WhiteSpace(style.WhiteSpacePreWrap), kx.Text(p.Message))),
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓", Label: "navigate"},
			{Key: "enter", Label: "select"},
			{Key: "esc", Label: p.Cancel.Value},
		},
		Options: []uicomponents.Option{p.Confirm, p.Cancel},
		OnSelect: func(opt uicomponents.Option) {
			action := p.OnCancel
			if opt.Value == p.Confirm.Value {
				action = p.OnConfirm
			}

			if action != nil {
				action()
			}
		},
		OnCancel: p.OnCancel,
	})
})
