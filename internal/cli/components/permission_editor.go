package components

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type PermissionConfigEditorStyles struct {
	Row, Secondary, Input style.Style
	Selected, Normal      style.Style
}

func NewPermissionConfigEditorStyles(s *theme.Scheme) PermissionConfigEditorStyles {
	c := styles.NewCommon(s)

	return PermissionConfigEditorStyles{
		Row:       c.Row,
		Secondary: c.Secondary,
		Input:     style.S().Flex(1),
		Selected:  c.Title.WhiteSpace(style.WhiteSpacePre),
		Normal:    c.Secondary.WhiteSpace(style.WhiteSpacePre),
	}
}

// PermissionConfigEditorProps defines the properties for the PermissionConfigEditor component.
type PermissionConfigEditorProps struct {
	Permissions  api.PermissionsResponse
	ErrorMessage string
	OnAddRule    func(scope api.PermissionScope, effect api.PermissionEffect, pattern string)
	OnRemoveRule func(scope api.PermissionScope, effect api.PermissionEffect, pattern string)
	OnEditRule   func(scope api.PermissionScope, effect api.PermissionEffect, oldPattern, newPattern string)
	OnClose      func()
	OnClearError func()
}

// PermissionConfigEditor is a 3-screen interactive permission rule configuration manager.
var PermissionConfigEditor = kx.FC("PermissionConfigEditor", func(props PermissionConfigEditorProps) kx.Node {
	sheet := styles.Use(NewPermissionConfigEditorStyles)

	step, setStep := kx.UseState(stepScope)
	scopeIndex, setScopeIndex := kx.UseState(0) // 0: Project, 1: Global
	tab, setTab := kx.UseState(0)
	initial, setInitial := kx.UseState(0)

	isEdit, setIsEdit := kx.UseState(false)
	editTarget, setEditTarget := kx.UseState("")
	inputText, setInputText := kx.UseState("")
	localError, setLocalError := kx.UseState("")

	inputRef := kx.UseRef[dom.Element](nil)
	trail.UseFocus(inputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  step() == stepInput,
	})

	// Resolve active scope
	activeScope := api.ScopeProject
	scopeTitle := "Project"

	if scopeIndex() == 1 {
		activeScope = api.ScopeGlobal
		scopeTitle = "Global"
	}

	scopePerms := props.Permissions.Project
	if activeScope == api.ScopeGlobal {
		scopePerms = props.Permissions.Global
	}

	effect, listName := api.EffectAllow, "allowlist"
	if tab() == 1 {
		effect, listName = api.EffectDeny, "denylist"
	}
	clearError := func() {
		setLocalError("")

		if props.OnClearError != nil {
			props.OnClearError()
		}
	}
	switchTab := func(i int) {
		setTab(i)
		setInitial(0)
		clearError()
	}
	openInput := func(edit bool, pattern string, index int) {
		setInitial(index)
		setIsEdit(edit)
		setEditTarget(pattern)
		setInputText(pattern)
		clearError()
		setStep(stepInput)
	}
	var actions []uicomponents.KeyAction

	switch step() {
	case stepScope:
		actions = []uicomponents.KeyAction{
			{Keys: []string{"up", "k", "ctrl+p"}, Hint: "↑/↓", Label: "Navigate", OnPress: func() { setScopeIndex(0) }},
			{Keys: []string{"down", "j", "ctrl+n"}, OnPress: func() { setScopeIndex(1) }},
			{Keys: []string{"enter"}, Label: "Select", OnPress: func() {
				setStep(stepRules)
				setInitial(0)
				clearError()
			}},
			{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: props.OnClose},
		}
	}

	bindings := uicomponents.UseKeyMap(actions, step() != stepInput)
	switch step() {
	case stepScope:
		notice := "Rules that apply only to this project (highest priority)"
		if scopeIndex() == 1 {
			notice = "Rules that apply across all projects"
		}

		return uicomponents.Panel.Props(
			uicomponents.PanelProps{
				Title:    "Permission Config Editor",
				Notice:   notice,
				Bindings: bindings,
			},
			term.Span.Style(sheet.Secondary, kx.Text("Select a config scope to edit:")),
			PermissionEditorList.Props(PermissionEditorListProps{
				Items:  []string{"Project", "Global"},
				Cursor: scopeIndex(),
			}),
		)
	case stepRules:
		active := tab()
		makeTab := func(name string, rules []string) uicomponents.Tab {
			return uicomponents.Tab{Label: fmt.Sprintf("%s (%d)", name, len(rules)), Content: func() kx.Node {
				return PermissionRulesTab.Props(
					PermissionRulesTabProps{
						Name:    name,
						Rules:   rules,
						Initial: initial(),
						Open:    openInput,
						Remove: func(pattern string) {
							if props.OnRemoveRule != nil {
								props.OnRemoveRule(activeScope, effect, pattern)
							}
						},
					},
				)
			}}
		}

		return uicomponents.Tabs.Props(
			uicomponents.TabsProps{
				Title: "Permissions — " + scopeTitle,
				Error: props.ErrorMessage,
				Tabs: []uicomponents.Tab{
					makeTab("allowlist", scopePerms.Allow),
					makeTab("denylist", scopePerms.Deny),
				},
				Active:      &active,
				OnChange:    switchTab,
				Numbered:    true,
				ArrowKeys:   true,
				SwitchHint:  "←/→",
				SwitchLabel: "Switch View",
				FooterActions: []uicomponents.KeyAction{
					{Keys: []string{"esc", "escape"}, Label: "Back", OnPress: func() {
						setStep(stepScope)
						clearError()
					}},
				},
			},
		)
	default:
		verb := "Add"
		if isEdit() {
			verb = "Edit"
		}

		return uicomponents.Panel.Props(
			uicomponents.PanelProps{
				Title:  fmt.Sprintf("%s Rule — %s — %s", verb, scopeTitle, listName),
				Notice: "Format: tool(pattern)",
				Error:  cmp.Or(localError(), props.ErrorMessage),
				Bindings: []uicomponents.KeyBinding{
					{Key: "enter", Label: "Save"},
					{Key: "esc", Label: "Cancel"},
				},
			},
			term.Span.Style(sheet.Secondary, kx.Text("Enter a permission rule:")),
			term.Box.Style(sheet.Row,
				term.Span.Style(sheet.Selected, kx.Text("❯ ")),
				term.Input(term.InputProps{
					Ref:   inputRef,
					Value: inputText(),
					Style: sheet.Input,
					OnValueChange: func(val string) {
						setInputText(val)

						if localError() != "" {
							setLocalError("")
						}
					},
					OnKeyDown: func(ke *event.KeyEvent) {
						switch {
						case ke.MatchString("enter"):
							ke.PreventDefault()
							ke.StopPropagation()

							rule := strings.TrimSpace(inputText())
							if rule == "" {
								setLocalError("Rule must not be empty")
								return
							}

							if !strings.Contains(rule, "(") || !strings.HasSuffix(rule, ")") {
								setLocalError("Invalid rule format: expected tool(pattern)")
								return
							}
							setLocalError("")

							if isEdit() {
								if props.OnEditRule != nil && rule != editTarget() {
									props.OnEditRule(activeScope, effect, editTarget(), rule)
								}
							} else {
								if props.OnAddRule != nil {
									props.OnAddRule(activeScope, effect, rule)
								}
							}
							setStep(stepRules)

						case ke.MatchString("esc", "escape"):
							ke.PreventDefault()
							ke.StopPropagation()
							setLocalError("")

							if props.OnClearError != nil {
								props.OnClearError()
							}
							setStep(stepRules)
						}
					},
				}),
			))
	}
})

type PermissionRulesTabProps struct {
	Name    string
	Rules   []string
	Initial int
	Open    func(bool, string, int)
	Remove  func(string)
}

var PermissionRulesTab = kx.FC("PermissionRulesTab", func(p PermissionRulesTabProps) kx.Node {
	sheet := styles.Use(NewPermissionConfigEditorStyles)
	rules := p.Rules
	cursor := uicomponents.UseCursor(len(rules), p.Initial)
	actions := []uicomponents.KeyAction{
		{Keys: []string{"up", "k", "ctrl+p"}, Hint: "↑/↓", Label: "Navigate", OnPress: func() { cursor.Move(-1) }},
		{Keys: []string{"down", "j", "ctrl+n"}, OnPress: func() { cursor.Move(1) }},
		{Keys: []string{"a", "A"}, Label: "Add rule", OnPress: func() { p.Open(false, "", cursor.Index) }},
		{
			Keys:     []string{"e", "E"},
			Label:    "Edit rule",
			Disabled: len(rules) == 0,
			OnPress:  func() { p.Open(true, rules[cursor.Index], cursor.Index) },
		},
		{
			Keys:     []string{"d", "D", "backspace", "delete"},
			Hint:     "d/⌫",
			Label:    "Delete rule",
			Disabled: len(rules) == 0,
			OnPress:  func() { p.Remove(rules[cursor.Index]) },
		},
	}
	uicomponents.UseTabChrome(uicomponents.TabChrome{Actions: actions})

	return kx.Fragment(
		kx.If(len(rules) == 0, func() kx.Node {
			return term.Span.Style(sheet.Secondary, kx.Text("No "+p.Name+" rules."))
		}),
		PermissionEditorList.Props(PermissionEditorListProps{
			Items:  rules,
			Cursor: cursor.Index,
		}),
	)
})

type PermissionEditorListProps struct {
	Items  []string
	Cursor int
}

var PermissionEditorList = kx.FC("PermissionEditorList", func(props PermissionEditorListProps) kx.Node {
	s := styles.Use(NewPermissionConfigEditorStyles)

	return kx.Map(props.Items, func(item string, i int) kx.Node {
		face, prefix := s.Normal, "  "
		if i == props.Cursor {
			face, prefix = s.Selected, "❯ "
		}

		return term.Box.Style(
			s.Row,
			term.Span.Style(face, kx.Text(prefix+item)),
		)
	})
})

type editorStep int

const (
	stepScope editorStep = iota
	stepRules
	stepInput
)
