package components

import (
	"cmp"
	"fmt"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const defaultEditableListMaxVisible = 8

// EditableListStyles holds themed styles for [EditableList].
type EditableListStyles struct {
	Outer     style.Style
	Primary   style.Style
	Secondary style.Style
	Muted     style.Style
}

// NewEditableListStyles constructs [EditableListStyles] from the active theme scheme.
func NewEditableListStyles(s *theme.Scheme) EditableListStyles {
	common := styles.NewCommon(s)
	pre := style.WhiteSpacePre

	return EditableListStyles{
		Outer: common.Column.Width(style.Pct(100)),
		Primary: style.S().
			Foreground(s.Color.Icon.Primary).
			Bold(true).
			WhiteSpace(pre),
		Secondary: common.Secondary.WhiteSpace(pre),
		Muted:     common.Muted.WhiteSpace(pre),
	}
}

// EditableListProps defines the properties for the [EditableList] component.
type EditableListProps struct {
	Header          string
	Items           []string
	EmptyText       string
	InheritedHeader string
	Inherited       []string
	MaxVisible      int
	Width           int
	AddLabel        string
	EditLabel       string
	Placeholder     string
	Helper          string
	Validate        func(string) string
	ValidateEdit    func(idx int, value string) string
	OnAdd           func(string)
	OnEdit          func(idx int, value string)
	OnDelete        func(idx int)
	OnReset         func()
	DeleteHint      string
	ExtraActions    []KeyAction
	OnSwitchScope   func()
	OnClearError    func()
	Standalone      bool
}

// EditableList renders a cursor-navigable string list editor with overflow
// pagination, add/edit/delete/reset shortcuts, [InlineInput], and an optional
// read-only inherited list below.
var EditableList = kx.FC("EditableList", func(props EditableListProps) kx.Node {
	sheet := styles.Use(NewEditableListStyles)
	winSize := term.UseViewportSize()
	cursor := UseCursor(len(props.Items), 0)

	inInput, setInInput := kx.UseState(false)
	editIndex, setEditIndex := kx.UseState(-1)
	inputText, setInputText := kx.UseState("")
	localError, setLocalError := kx.UseState("")

	width := resolveSettingWidth(props.Width, int(winSize.Width))
	maxVis := resolveEditableMaxVisible(props.MaxVisible, int(winSize.Height))
	start, end := editableWindow(cursor.Index, len(props.Items), maxVis)

	clearError := func() {
		setLocalError("")

		if props.OnClearError != nil {
			props.OnClearError()
		}
	}

	openInput := func(idx int, initial string) {
		setEditIndex(idx)
		setInputText(initial)
		setInInput(true)
		clearError()
	}

	actions := buildEditableActions(props, cursor, clearError, openInput)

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
		kx.If(props.Header != "", func() kx.Node {
			return renderListRow(sheet.Secondary, props.Header, width)
		}),
		kx.If(len(props.Items) == 0 && props.EmptyText != "", func() kx.Node {
			return renderListRow(sheet.Secondary, props.EmptyText, width)
		}),
		kx.If(start > 0, func() kx.Node {
			return renderListRow(sheet.Muted, fmt.Sprintf("  ↑ %d more", start), width)
		}),
		kx.Map(props.Items[start:end], func(item string, i int) kx.Node {
			if start+i == cursor.Index {
				return renderListRow(sheet.Primary, "❯ "+item, width)
			}

			return renderListRow(sheet.Secondary, "  "+item, width)
		}),
		kx.If(end < len(props.Items), func() kx.Node {
			return renderListRow(sheet.Muted, fmt.Sprintf("  ↓ %d more", len(props.Items)-end), width)
		}),
		kx.If(len(props.Inherited) > 0, func() kx.Node {
			return kx.Fragment(
				renderListRow(sheet.Muted, " ", width),
				kx.If(props.InheritedHeader != "", func() kx.Node {
					return renderListRow(sheet.Muted, props.InheritedHeader, width)
				}),
				kx.Map(props.Inherited, func(item string, _ int) kx.Node {
					return renderListRow(sheet.Muted, "  "+item, width)
				}),
			)
		}),
		kx.If(inInput(), func() kx.Node {
			label := cmp.Or(props.AddLabel, "Add item:")
			if editIndex() >= 0 {
				label = cmp.Or(props.EditLabel, "Edit item:")
			}

			inlineErr := ""
			if props.Standalone {
				inlineErr = localError()
			}

			return InlineInput.Props(InlineInputProps{
				Label:       label,
				Value:       inputText(),
				Placeholder: props.Placeholder,
				Helper:      props.Helper,
				Error:       inlineErr,
				Width:       width,
				OnChange: func(val string) {
					setInputText(val)

					if localError() != "" {
						setLocalError("")
					}
				},
				OnSubmit: func(val string) {
					idx := editIndex()

					var errMsg string
					if idx >= 0 && props.ValidateEdit != nil {
						errMsg = props.ValidateEdit(idx, val)
					} else if props.Validate != nil {
						errMsg = props.Validate(val)
					}

					if errMsg != "" {
						setLocalError(errMsg)
						return
					}

					if idx >= 0 {
						if props.OnEdit != nil {
							props.OnEdit(idx, val)
						}
					} else if props.OnAdd != nil {
						props.OnAdd(val)
					}

					setInInput(false)
					setEditIndex(-1)
					setInputText("")
				},
				OnCancel: func() {
					clearError()
					setInInput(false)
					setEditIndex(-1)
					setInputText("")
				},
			})
		}),
		kx.If(props.Standalone && len(standaloneBindings) > 0, func() kx.Node {
			return KeyboardHint.Props(KeyboardHintProps{Bindings: standaloneBindings})
		}),
	)
})

func buildEditableActions(
	props EditableListProps,
	cursor Cursor,
	clearError func(),
	openInput func(idx int, initial string),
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

	cur := cursor.Index
	hasItems := len(props.Items) > 0

	actions = append(actions,
		KeyAction{
			Keys:     []string{"up", "k", "ctrl+p"},
			Hint:     "↑/↓",
			Label:    "Move",
			Disabled: !hasItems,
			OnPress:  func() { cursor.Move(-1) },
		},
		KeyAction{
			Keys:     []string{"down", "j", "ctrl+n"},
			Disabled: !hasItems,
			OnPress:  func() { cursor.Move(1) },
		},
		KeyAction{
			Keys:     []string{"a", "A"},
			Label:    "Add",
			Disabled: props.OnAdd == nil,
			OnPress:  func() { openInput(-1, "") },
		},
		KeyAction{
			Keys:     []string{"e", "E"},
			Label:    "Edit",
			Disabled: !hasItems || props.OnEdit == nil,
			OnPress:  func() { openInput(cur, props.Items[cur]) },
		},
		KeyAction{
			Keys:     []string{"d", "D", "backspace", "delete"},
			Hint:     cmp.Or(props.DeleteHint, "d/⌫"),
			Label:    "Delete",
			Disabled: !hasItems || props.OnDelete == nil,
			OnPress: func() {
				clearError()
				props.OnDelete(cur)
			},
		},
	)

	if props.OnReset != nil {
		actions = append(actions, KeyAction{
			Keys:     []string{"r", "x"},
			Hint:     "r/x",
			Label:    "Reset",
			Disabled: !hasItems,
			OnPress: func() {
				clearError()
				props.OnReset()
			},
		})
	}

	return actions
}

func renderListRow(st style.Style, text string, width int) kx.Node {
	if text == "" {
		text = " "
	}

	return term.Box(term.BoxProps{}, term.Span.Style(st, kx.Text(truncateLine(text, width))))
}

func resolveEditableMaxVisible(propMax, viewportHeight int) int {
	if propMax > 0 {
		return propMax
	}

	if viewportHeight > 0 {
		return max(viewportHeight-12, 5)
	}

	return defaultEditableListMaxVisible
}

func editableWindow(cur, count, size int) (start, end int) {
	if size < 1 {
		size = 1
	}

	if count <= size {
		return 0, count
	}

	start = max(min(cur-size/2, count-size), 0)

	return start, start + size
}
