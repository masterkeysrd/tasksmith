package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
)

type warningConfirmProps struct {
	title, message      string
	confirm, cancel     uicomponents.Option
	onConfirm, onCancel func()
}

var warningConfirmPrompt = kitex.FC("WarningConfirmPrompt", func(p warningConfirmProps) kitex.Node {
	common := styles.UseCommon()

	return Picker(PickerProps{
		Title: p.title,
		Header: kitex.Box.Style(common.Column.MarginBottom(1),
			kitex.Span.Style(common.Warning.WhiteSpace(style.WhiteSpacePreWrap), kitex.Text(p.message))),
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓", Label: "navigate"},
			{Key: "enter", Label: "select"},
			{Key: "esc", Label: p.cancel.Value},
		},
		Options: []uicomponents.Option{p.confirm, p.cancel},
		OnSelect: func(opt uicomponents.Option) {
			action := p.onCancel
			if opt.Value == p.confirm.Value {
				action = p.onConfirm
			}

			if action != nil {
				action()
			}
		},
		OnCancel: p.onCancel,
	})
})
