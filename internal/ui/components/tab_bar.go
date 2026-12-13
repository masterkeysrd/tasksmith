package components

import (
	"fmt"
	"strconv"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type TabBarStyles struct {
	Bar      style.Style
	Group    style.Style
	Active   style.Style
	Inactive style.Style
	Meta     style.Style
}

func NewTabBarStyles(s *theme.Scheme) TabBarStyles {
	common := styles.NewCommon(s)

	return TabBarStyles{
		Bar: common.Row.
			Display(style.DisplayFlex).
			FlexWrap(style.FlexWrapOn).
			Gap(0, 4),
		Group: common.Row.
			Display(style.DisplayFlex).
			FlexWrap(style.FlexWrapOn).
			Gap(0, 2),
		Active: common.Accent.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		Inactive: common.Muted.
			WhiteSpace(style.WhiteSpacePre),
		Meta: common.Muted.
			WhiteSpace(style.WhiteSpacePreWrap),
	}
}

// TabItem describes a single tab entry in [TabBar].
type TabItem struct {
	Label string
}

// TabBarProps configures the [TabBar] component.
type TabBarProps struct {
	Tabs         []TabItem
	Active       int
	Numbered     bool
	Meta         string
	MetaNode     kx.Node
	MarginBottom int
}

// TabBar renders a wrapping horizontal tab strip with the active tab
// highlighted in accent brackets and an optional muted metadata suffix.
var TabBar = kx.FC("TabBar", func(props TabBarProps) kx.Node {
	st := styles.Use(NewTabBarStyles)

	if len(props.Tabs) == 0 {
		return kx.Empty()
	}

	barStyle := st.Bar
	if props.MarginBottom > 0 {
		barStyle = barStyle.MarginBottom(props.MarginBottom)
	}

	meta := props.MetaNode
	if meta == nil && props.Meta != "" {
		meta = term.Span.Style(st.Meta, kx.Text(props.Meta))
	}

	return term.Box.Style(barStyle,
		term.Box.Style(st.Group,
			kx.Map(props.Tabs, func(tab TabItem, i int) kx.Node {
				label := tab.Label
				if props.Numbered {
					label = fmt.Sprintf("%d %s", i+1, label)
				}

				if i == props.Active {
					return term.Span.Style(st.Active, kx.Text("["+label+"]"))
				}

				return term.Span.Style(st.Inactive, kx.Text(label))
			}),
		),
		kx.If(meta != nil, func() kx.Node {
			return meta
		}),
	)
})

// TabKeyActions builds [UseKeyMap]-compatible actions for cycling tabs via
// tab/shift+tab and jumping directly via number keys 1..count (up to 9).
// Only one concise hint ("tab / 1-N  Switch tab") is advertised when count > 1.
func TabKeyActions(count, active int, setActive func(int), disabled bool) []KeyAction {
	if count <= 1 || setActive == nil {
		return nil
	}

	active = ClampCursor(active, count)
	maxDirect := min(count, 9)
	hint := fmt.Sprintf("tab / 1-%d", maxDirect)

	actions := make([]KeyAction, 0, 2+maxDirect)
	actions = append(actions,
		KeyAction{
			Keys:     []string{"tab"},
			Hint:     hint,
			Label:    "Switch tab",
			Disabled: disabled,
			OnPress: func() {
				setActive((active + 1) % count)
			},
		},
		KeyAction{
			Keys:     []string{"shift+tab"},
			Disabled: disabled,
			OnPress: func() {
				setActive((active - 1 + count) % count)
			},
		},
	)

	for i := range maxDirect {
		idx := i
		actions = append(actions, KeyAction{
			Keys:     []string{strconv.Itoa(idx + 1)},
			Disabled: disabled,
			OnPress: func() {
				setActive(idx)
			},
		})
	}

	return actions
}
