package components

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/core/key"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type ActionMenuStyles struct {
	Menu       style.Style
	Row        style.Style
	RowHover   style.Style
	Selected   style.Style
	Unselected style.Style
	Badge      style.Style
}

func NewActionMenuStyles(s *theme.Scheme) ActionMenuStyles {
	common := styles.NewCommon(s)

	return ActionMenuStyles{
		Menu:     common.Column.Width(style.Pct(100)),
		Row:      common.Row.Width(style.Pct(100)),
		RowHover: style.S().Background(styles.HoverBackground(s)),
		Selected: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary).
			WhiteSpace(style.WhiteSpacePreWrap),
		Unselected: common.Primary.WhiteSpace(style.WhiteSpacePreWrap),
		Badge:      common.Muted.WhiteSpace(style.WhiteSpacePre),
	}
}

// ActionMenuItem defines one selectable row in an [ActionMenu].
type ActionMenuItem struct {
	ID         string
	Label      string
	Shortcut   string
	Badge      string
	BadgeStyle *style.Style
}

// ActionMenuProps defines the properties for the [ActionMenu] component.
type ActionMenuProps struct {
	Items           []ActionMenuItem
	InitialIndex    int
	Selected        *int
	OnChange        func(index int)
	OnSelect        func(index int, item ActionMenuItem)
	Numbered        bool
	Indent          int
	Disabled        bool
	UnselectedStyle *style.Style
}

// ActionMenu is an embeddable interactive selection menu supporting arrow/vi
// navigation, optional numbering, per-item letter shortcuts, and aligned badges.
var ActionMenu = kx.FC("ActionMenu", func(props ActionMenuProps) kx.Node {
	sheet := styles.Use(NewActionMenuStyles)
	cursor := UseCursor(len(props.Items), props.InitialIndex)

	cur := cursor.Index
	if props.Selected != nil {
		cur = ClampCursor(*props.Selected, len(props.Items))
	}

	setIndex := func(next int) {
		next = ClampCursor(next, len(props.Items))
		if props.Selected == nil {
			cursor.Set(next)
		}

		if next != cur && props.OnChange != nil {
			props.OnChange(next)
		}
	}

	trail.UseInput(func(input string, k event.KeyEvent) {
		if props.Disabled || len(props.Items) == 0 {
			return
		}

		for i, item := range props.Items {
			if matchMenuShortcutExact(input, k, item.Shortcut) {
				setIndex(i)

				if props.OnSelect != nil {
					props.OnSelect(i, item)
				}

				return
			}
		}

		for i, item := range props.Items {
			if matchMenuShortcut(input, k, item.Shortcut) {
				setIndex(i)

				if props.OnSelect != nil {
					props.OnSelect(i, item)
				}

				return
			}
		}

		if props.Numbered {
			if d := MenuDigit(k.Key); d >= 1 && d <= len(props.Items) {
				idx := d - 1
				setIndex(idx)

				if props.OnSelect != nil {
					props.OnSelect(idx, props.Items[idx])
				}

				return
			}
		}

		if next, handled := StepCursor(cur, len(props.Items), k); handled {
			if next != cur {
				setIndex(next)
			}

			return
		}

		if k.MatchString("enter") && props.OnSelect != nil {
			props.OnSelect(cur, props.Items[cur])
		}
	}, trail.InputOptions{IsActive: !props.Disabled})

	if len(props.Items) == 0 {
		return nil
	}

	unselectedStyle := sheet.Unselected
	if props.UnselectedStyle != nil {
		unselectedStyle = *props.UnselectedStyle
	}

	maxLabelWidth := 0

	for i, item := range props.Items {
		if item.Badge == "" {
			continue
		}

		w := utf8.RuneCountInString(actionMenuDisplayLabel(i, item, props.Numbered))
		if w > maxLabelWidth {
			maxLabelWidth = w
		}
	}

	indentStr := ""
	if props.Indent > 0 {
		indentStr = strings.Repeat(" ", props.Indent)
	}

	return ui.Box.Style(sheet.Menu, kx.Map(props.Items, func(item ActionMenuItem, i int) kx.Node {
		label := actionMenuDisplayLabel(i, item, props.Numbered)
		prefix := "  "
		row := unselectedStyle

		if i == cur {
			prefix = "❯ "
			row = sheet.Selected
		}
		pre := row.WhiteSpace(style.WhiteSpacePre)

		if item.Badge != "" {
			label += strings.Repeat(" ", max(maxLabelWidth-utf8.RuneCountInString(label)+3, 1))
			row = pre
		}

		rowProps := ui.BoxProps{Style: sheet.Row}
		if !props.Disabled {
			rowProps.Style = sheet.Row.Hover(sheet.RowHover)
			rowProps.OnMouseEnter = func(*event.MouseEvent) {
				setIndex(i)
			}
			rowProps.OnClick = func(ev *event.MouseEvent) {
				if ev.Button != event.ButtonLeft {
					return
				}
				setIndex(i)

				if props.OnSelect != nil {
					props.OnSelect(i, item)
				}
			}
		}

		return ui.Box(rowProps,
			ui.Span.Style(pre, kx.Text(indentStr+prefix)),
			ui.Span.Style(row, kx.Text(label)),
			kx.If(item.Badge != "", func() kx.Node {
				badge := sheet.Badge
				if item.BadgeStyle != nil {
					badge = item.BadgeStyle.WhiteSpace(style.WhiteSpacePre)
				}

				return ui.Span.Style(badge, kx.Text(item.Badge))
			}),
		)
	}))
})

// MenuDigit maps an unmodified '1'..'9' key press to its 1-based menu index,
// returning 0 for any other key.
func MenuDigit(k key.Key) int {
	if k.Mod != 0 {
		return 0
	}

	text := k.Text
	if text == "" && k.Code >= '1' && k.Code <= '9' {
		text = string(k.Code)
	}

	if utf8.RuneCountInString(text) != 1 {
		return 0
	}

	digit, _ := utf8.DecodeRuneInString(text)
	if digit < '1' || digit > '9' {
		return 0
	}

	return int(digit - '0')
}

func matchMenuShortcutExact(input string, k event.KeyEvent, shortcut string) bool {
	if utf8.RuneCountInString(shortcut) != 1 {
		return false
	}

	if k.Mod&^(key.ModShift|key.ModCapsLock) != 0 {
		return false
	}

	r, _ := utf8.DecodeRuneInString(shortcut)
	if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
		return false
	}

	shifted := k.Mod&key.ModShift != 0
	if r >= 'A' && r <= 'Z' {
		return input == shortcut || k.Code == r || (shifted && k.MatchString(strings.ToLower(shortcut), shortcut))
	}

	return !shifted && input != strings.ToUpper(shortcut) && k.Code != unicode.ToUpper(r) &&
		(input == shortcut || k.MatchString(shortcut))
}

func matchMenuShortcut(input string, k event.KeyEvent, shortcut string) bool {
	if shortcut == "" {
		return false
	}

	if utf8.RuneCountInString(shortcut) == 1 {
		if k.Mod&^(key.ModShift|key.ModCapsLock) != 0 {
			return false
		}

		r, _ := utf8.DecodeRuneInString(shortcut)
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return strings.EqualFold(input, shortcut) ||
				k.MatchString(strings.ToLower(shortcut), strings.ToUpper(shortcut))
		}

		return input == shortcut || k.MatchString(shortcut)
	}

	return k.MatchString(shortcut)
}

func actionMenuDisplayLabel(index int, item ActionMenuItem, numbered bool) string {
	if numbered {
		return fmt.Sprintf("%d. %s", index+1, item.Label)
	}

	return item.Label
}
