package components

import (
	"github.com/charmbracelet/x/ansi"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type KVListStyles struct {
	Common styles.Common
	List   style.Style
	Row    style.Style
	Label  style.Style
	Value  style.Style
}

func NewKVListStyles(s *theme.Scheme) KVListStyles {
	common := styles.NewCommon(s)

	return KVListStyles{
		Common: common,
		List:   common.Column,
		Row: common.Row.
			Display(style.DisplayFlex).
			Gap(0, 1),
		Label: common.Secondary.
			MinWidth(style.Cells(0)).
			Flex(0, 0),
		Value: common.Column.
			Flex(1).
			MinWidth(style.Cells(0)),
	}
}

type KVItem struct {
	Label     string
	Value     string
	ValueNode kx.Node
	Tone      Tone
	OmitEmpty bool
}

type KVListProps struct {
	Items         []KVItem
	Indent        int
	MinLabelWidth int
}

var KVList = kx.FC("KVList", func(props KVListProps) kx.Node {
	st := styles.Use(NewKVListStyles)
	winSize := term.UseViewportSize()
	width := props.MinLabelWidth
	hasLabels := props.MinLabelWidth > 0
	var visible []KVItem

	for _, item := range props.Items {
		if item.OmitEmpty && item.Value == "" && item.ValueNode == nil {
			continue
		}

		visible = append(visible, item)
		if item.Label != "" {
			hasLabels = true
			width = max(width, ansi.StringWidth(item.Label))
		}
	}

	labelWidth := 0
	if hasLabels {
		labelWidth = width + 1
		if avail := int(winSize.Width) - props.Indent; avail > 0 {
			labelWidth = min(labelWidth, max(1, avail/2))
		}
	}
	labelStyle := st.Label.Width(style.Cells(labelWidth))

	return term.Box.Style(st.List.PaddingLeft(props.Indent),
		kx.Map(visible, func(item KVItem, _ int) kx.Node {
			value := item.ValueNode
			if value == nil {
				face := item.Tone.textStyle(st.Common).WhiteSpace(style.WhiteSpacePreWrap)
				value = term.Span.Style(face, kx.Text(item.Value))
			}

			labelText := ""
			if item.Label != "" {
				labelText = item.Label + ":"
			}

			return term.Box.Style(st.Row,
				kx.If(hasLabels, func() kx.Node {
					return term.Span.Style(labelStyle, kx.Text(labelText))
				}),
				term.Box.Style(st.Value, value),
			)
		}),
	)
})
