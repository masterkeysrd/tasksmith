package components

import (
	"cmp"
	"fmt"

	"github.com/charmbracelet/x/ansi"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const (
	defaultSettingLabelWidth     = 22
	defaultSettingEffectiveWidth = 14
)

// SettingListStyles holds themed styles for [SettingList].
type SettingListStyles struct {
	Common    styles.Common
	Outer     style.Style
	Row       style.Style
	Primary   style.Style
	Secondary style.Style
	Muted     style.Style
	Wrap      style.Style
}

// NewSettingListStyles constructs [SettingListStyles] from the active theme scheme.
func NewSettingListStyles(s *theme.Scheme) SettingListStyles {
	common := styles.NewCommon(s)
	pre := style.WhiteSpacePre

	return SettingListStyles{
		Common: common,
		Outer:  common.Column.Width(style.Pct(100)),
		Row:    common.Row.Width(style.Pct(100)),
		Primary: style.S().
			Foreground(s.Color.Icon.Primary).
			Bold(true).
			WhiteSpace(pre),
		Secondary: common.Secondary.WhiteSpace(pre),
		Muted:     common.Muted.WhiteSpace(pre),
		Wrap:      common.Muted.OverflowWrap(style.OverflowWrapAnywhere),
	}
}

// SettingItem describes one row in a [SettingList].
type SettingItem struct {
	ID            string
	Label         string
	Description   string
	Key           string
	KeyNote       string
	Effective     string
	EffectiveTone Tone
	Override      string
	Preview       string
	LockedReason  string
	CanEdit       bool
	EditTitle     string
	InitialValue  string
	Placeholder   string
	EditHelper    string
	Validate      func(string) string
	OnToggle      func()
	OnEdit        func(string)
	OnReset       func()
}

// SettingListProps defines the properties for the [SettingList] component.
type SettingListProps struct {
	HeaderLabel     string
	HeaderEffective string
	HeaderOverride  string
	Items           []SettingItem
	EmptyText       string
	Width           int
	LabelWidth      int
	EffectiveWidth  int
	ResetHint       string
	ExtraActions    []KeyAction
	OnSwitchScope   func()
	OnClearError    func()
	Standalone      bool
}

// SettingList renders a 3-column cursor-navigable settings table with footer
// metadata, inline editing via [InlineInput], and [UseTabChrome] integration.
var SettingList = kx.FC("SettingList", func(props SettingListProps) kx.Node {
	sheet := styles.Use(NewSettingListStyles)
	winSize := term.UseViewportSize()
	cursor := UseCursor(len(props.Items), 0)

	inInput, setInInput := kx.UseState(false)
	inputText, setInputText := kx.UseState("")
	localError, setLocalError := kx.UseState("")

	width := resolveSettingWidth(props.Width, int(winSize.Width))
	labelWidth := cmp.Or(props.LabelWidth, defaultSettingLabelWidth)
	effWidth := cmp.Or(props.EffectiveWidth, defaultSettingEffectiveWidth)

	var selected SettingItem
	hasItems := len(props.Items) > 0

	if hasItems {
		selected = props.Items[cursor.Index]
	}

	clearError := func() {
		setLocalError("")

		if props.OnClearError != nil {
			props.OnClearError()
		}
	}

	locked := !hasItems || selected.LockedReason != ""
	canToggle := !locked && selected.OnToggle != nil
	canEdit := !locked && selected.CanEdit && selected.OnEdit != nil
	canReset := !locked && selected.OnReset != nil

	actions := buildSettingActions(
		props,
		cursor,
		selected,
		canToggle,
		canEdit,
		canReset,
		clearError,
		func() {
			clearError()
			setInputText(selected.InitialValue)
			setInInput(true)
		},
	)

	chromeActions := actions
	if props.Standalone {
		chromeActions = nil
	}

	UseTabChrome(TabChrome{
		Actions:          chromeActions,
		Error:            localError(),
		LockKeys:         props.Standalone || inInput(),
		OverrideBindings: InlineInputBindings(),
	})

	standaloneBindings := UseKeyMap(actions, props.Standalone && !inInput())
	if props.Standalone && inInput() {
		standaloneBindings = InlineInputBindings()
	}

	return term.Box.Style(
		sheet.Outer,
		kx.IfElseFn(!hasItems,
			func() kx.Node {
				return term.Box(
					term.BoxProps{},
					term.Span.Style(sheet.Secondary, kx.Text(truncateLine(props.EmptyText, width))),
				)
			},
			func() kx.Node {
				return renderSettingBody(
					sheet,
					props,
					selected,
					cursor.Index,
					width,
					labelWidth,
					effWidth,
				)
			},
		),
		kx.If(inInput(), func() kx.Node {
			inlineErr := ""
			if props.Standalone {
				inlineErr = localError()
			}

			return InlineInput.Props(InlineInputProps{
				Label:       cmp.Or(selected.EditTitle, fmt.Sprintf("Edit %s:", selected.Label)),
				Value:       inputText(),
				Placeholder: selected.Placeholder,
				Helper:      selected.EditHelper,
				Error:       inlineErr,
				Width:       width,
				OnChange: func(val string) {
					setInputText(val)

					if localError() != "" {
						setLocalError("")
					}
				},
				OnSubmit: func(val string) {
					if selected.Validate != nil {
						if errMsg := selected.Validate(val); errMsg != "" {
							setLocalError(errMsg)
							return
						}
					}

					if selected.OnEdit != nil {
						selected.OnEdit(val)
					}

					setInInput(false)
					setInputText("")
				},
				OnCancel: func() {
					clearError()
					setInInput(false)
					setInputText("")
				},
			})
		}),
		kx.If(props.Standalone && len(standaloneBindings) > 0, func() kx.Node {
			return KeyboardHint.Props(KeyboardHintProps{Bindings: standaloneBindings})
		}),
	)
})

func buildSettingActions(
	props SettingListProps,
	cursor Cursor,
	selected SettingItem,
	canToggle, canEdit, canReset bool,
	clearError, openEdit func(),
) []KeyAction {
	var actions []KeyAction

	if props.OnSwitchScope != nil {
		actions = append(actions, KeyAction{
			Keys:  []string{"s"},
			Label: "Scope",
			OnPress: func() {
				cursor.Set(0)
				props.OnSwitchScope()
			},
		})
	}

	actions = append(actions, props.ExtraActions...)

	actions = append(actions,
		KeyAction{
			Keys:     []string{"up", "k", "ctrl+p"},
			Hint:     "↑/↓",
			Label:    "Move",
			Disabled: len(props.Items) == 0,
			OnPress:  func() { cursor.Move(-1) },
		},
		KeyAction{
			Keys:     []string{"down", "j", "ctrl+n"},
			Disabled: len(props.Items) == 0,
			OnPress:  func() { cursor.Move(1) },
		},
		KeyAction{
			Keys:     []string{"space", "enter", "t"},
			Label:    "Toggle",
			Disabled: !canToggle,
			OnPress: func() {
				clearError()
				selected.OnToggle()
			},
		},
		KeyAction{
			Keys:     []string{"e", "E"},
			Label:    "Edit",
			Disabled: !canEdit,
			OnPress:  openEdit,
		},
		KeyAction{
			Keys:     []string{"r", "x", "backspace", "delete"},
			Hint:     cmp.Or(props.ResetHint, "r/x"),
			Label:    "Reset",
			Disabled: !canReset,
			OnPress: func() {
				clearError()
				selected.OnReset()
			},
		},
	)

	return actions
}

func renderSettingBody(
	sheet SettingListStyles,
	props SettingListProps,
	selected SettingItem,
	cursorIdx, width, labelWidth, effWidth int,
) kx.Node {
	headerText := formatSettingColumns(
		cmp.Or(props.HeaderLabel, "Setting"),
		cmp.Or(props.HeaderEffective, "Effective"),
		cmp.Or(props.HeaderOverride, "Override"),
		labelWidth,
		effWidth,
	)

	keyFooter := ""
	if selected.Key != "" {
		keyFooter = "key: " + selected.Key
		if note := cmp.Or(selected.LockedReason, selected.KeyNote); note != "" {
			keyFooter += " · " + note
		}
	}

	return kx.Fragment(
		term.Box(term.BoxProps{}, term.Span.Style(sheet.Muted, kx.Text(truncateLine(headerText, width)))),
		kx.Map(props.Items, func(item SettingItem, i int) kx.Node {
			return renderSettingRow(sheet, item, cursorIdx == i, width, labelWidth, effWidth)
		}),
		term.Box(term.BoxProps{}, term.Span.Style(sheet.Muted, kx.Text(" "))),
		kx.If(selected.Description != "", func() kx.Node {
			return term.Box.Style(
				sheet.Outer.PaddingLeft(2),
				term.Span.Style(sheet.Wrap, kx.Text(selected.Description)),
			)
		}),
		kx.If(selected.Preview != "", func() kx.Node {
			return term.Box.Style(
				sheet.Outer.PaddingLeft(2),
				term.Span.Style(sheet.Wrap, kx.Text(selected.Preview)),
			)
		}),
		kx.If(keyFooter != "", func() kx.Node {
			return term.Box.Style(
				sheet.Outer.PaddingLeft(2),
				term.Span.Style(sheet.Wrap, kx.Text(keyFooter)),
			)
		}),
	)
}

func renderSettingRow(
	sheet SettingListStyles,
	item SettingItem,
	selected bool,
	width, labelWidth, effWidth int,
) kx.Node {
	rowStyle := sheet.Secondary
	if selected {
		rowStyle = sheet.Primary
	}

	mark := "  "
	if selected {
		mark = "❯ "
	}

	labelCell := mark + padCell(item.Label, labelWidth)
	effCell := padCell(item.Effective, effWidth)
	overCell := item.Override

	if width > 0 {
		total := ansi.StringWidth(labelCell) + ansi.StringWidth(effCell) + ansi.StringWidth(overCell)
		if total > width {
			joined := truncateLine(labelCell+effCell+overCell, width)
			return term.Box(term.BoxProps{}, term.Span.Style(rowStyle, kx.Text(joined)))
		}
	}

	effStyle := rowStyle
	if item.EffectiveTone != ToneDefault {
		effStyle = item.EffectiveTone.textStyle(sheet.Common).WhiteSpace(style.WhiteSpacePre)
	}

	return term.Box.Style(
		sheet.Row,
		term.Span.Style(rowStyle, kx.Text(labelCell)),
		term.Span.Style(effStyle, kx.Text(effCell)),
		term.Span.Style(rowStyle, kx.Text(overCell)),
	)
}

func resolveSettingWidth(propWidth, viewportWidth int) int {
	if propWidth > 0 {
		return propWidth
	}

	if viewportWidth > 0 {
		return max(viewportWidth-6, 24)
	}

	return 0
}

func formatSettingColumns(label, effective, override string, labelWidth, effWidth int) string {
	return padCell(label, labelWidth) + padCell(effective, effWidth) + override
}

func padCell(s string, width int) string {
	return fmt.Sprintf("%-*s", width, s)
}

func truncateLine(s string, width int) string {
	if width <= 0 {
		return s
	}

	out, _ := strutils.TruncateLine(s, width, "…")

	return out
}
