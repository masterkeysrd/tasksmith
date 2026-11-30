package components

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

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

type editorStep int

const (
	stepScope editorStep = iota
	stepRules
	stepInput
)

type permissionEditorStyles struct {
	row, secondary, input style.Style
	selected, normal      style.Style
}

func newPermissionEditorStyles(s *theme.Scheme) permissionEditorStyles {
	c := styles.NewCommon(s)

	return permissionEditorStyles{
		row:       c.Row,
		secondary: c.Secondary,
		input:     style.S().Flex(1),
		selected:  c.Title.WhiteSpace(style.WhiteSpacePre),
		normal:    c.Secondary.WhiteSpace(style.WhiteSpacePre),
	}
}

func permissionEditorList(s permissionEditorStyles, items []string, cursor int) kitex.Node {
	return kitex.Map(items, func(item string, i int) kitex.Node {
		face, prefix := s.normal, "  "
		if i == cursor {
			face, prefix = s.selected, "❯ "
		}

		return kitex.Box.Style(
			s.row,
			kitex.Span.Style(face, kitex.Text(prefix+item)),
		)
	})
}

// PermissionConfigEditor is a 3-screen interactive permission rule configuration manager.
func PermissionConfigEditor(props PermissionConfigEditorProps) kitex.Node {
	return permissionConfigEditorFC.Props(props)
}

var permissionConfigEditorFC = kitex.FC("PermissionConfigEditor", func(props PermissionConfigEditorProps) kitex.Node {
	sheet := styles.Use(newPermissionEditorStyles)

	step, setStep := kitex.UseState(stepScope)
	scopeIndex, setScopeIndex := kitex.UseState(0) // 0: Project, 1: Global
	tab, setTab := kitex.UseState(0)
	initial, setInitial := kitex.UseState(0)

	isEdit, setIsEdit := kitex.UseState(false)
	editTarget, setEditTarget := kitex.UseState("")
	inputText, setInputText := kitex.UseState("")
	localError, setLocalError := kitex.UseState("")

	inputRef := kitex.UseRef[dom.Element](nil)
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

		return uicomponents.Panel(
			uicomponents.PanelProps{
				Title:    "Permission Config Editor",
				Notice:   notice,
				Bindings: bindings,
			},
			kitex.Span.Style(sheet.secondary, kitex.Text("Select a config scope to edit:")),
			permissionEditorList(sheet, []string{"Project", "Global"}, scopeIndex()),
		)
	case stepRules:
		active := tab()
		makeTab := func(name string, rules []string) uicomponents.Tab {
			return uicomponents.Tab{Label: fmt.Sprintf("%s (%d)", name, len(rules)), Content: func() kitex.Node {
				return permissionRulesTab.Props(
					permissionRulesProps{
						name:    name,
						rules:   rules,
						initial: initial(),
						open:    openInput,
						remove: func(pattern string) {
							if props.OnRemoveRule != nil {
								props.OnRemoveRule(activeScope, effect, pattern)
							}
						},
					},
				)
			}}
		}

		return uicomponents.Tabs(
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

		return uicomponents.Panel(
			uicomponents.PanelProps{
				Title:  fmt.Sprintf("%s Rule — %s — %s", verb, scopeTitle, listName),
				Notice: "Format: tool(pattern)",
				Error:  cmp.Or(localError(), props.ErrorMessage),
				Bindings: []uicomponents.KeyBinding{
					{Key: "enter", Label: "Save"},
					{Key: "esc", Label: "Cancel"},
				},
			},
			kitex.Span.Style(sheet.secondary, kitex.Text("Enter a permission rule:")),
			kitex.Box.Style(sheet.row,
				kitex.Span.Style(sheet.selected, kitex.Text("❯ ")),
				kitex.Input(kitex.InputProps{
					Ref:   inputRef,
					Value: inputText(),
					Style: sheet.input,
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

type permissionRulesProps struct {
	name    string
	rules   []string
	initial int
	open    func(bool, string, int)
	remove  func(string)
}

var permissionRulesTab = kitex.FC("PermissionRulesTab", func(p permissionRulesProps) kitex.Node {
	sheet := styles.Use(newPermissionEditorStyles)
	rules := p.rules
	cursor := uicomponents.UseCursor(len(rules), p.initial)
	actions := []uicomponents.KeyAction{
		{Keys: []string{"up", "k", "ctrl+p"}, Hint: "↑/↓", Label: "Navigate", OnPress: func() { cursor.Move(-1) }},
		{Keys: []string{"down", "j", "ctrl+n"}, OnPress: func() { cursor.Move(1) }},
		{Keys: []string{"a", "A"}, Label: "Add rule", OnPress: func() { p.open(false, "", cursor.Index) }},
		{
			Keys:     []string{"e", "E"},
			Label:    "Edit rule",
			Disabled: len(rules) == 0,
			OnPress:  func() { p.open(true, rules[cursor.Index], cursor.Index) },
		},
		{
			Keys:     []string{"d", "D", "backspace", "delete"},
			Hint:     "d/⌫",
			Label:    "Delete rule",
			Disabled: len(rules) == 0,
			OnPress:  func() { p.remove(rules[cursor.Index]) },
		},
	}
	uicomponents.UseTabChrome(uicomponents.TabChrome{Actions: actions})

	return kitex.Fragment(
		kitex.If(len(rules) == 0, func() kitex.Node {
			return kitex.Span.Style(sheet.secondary, kitex.Text("No "+p.name+" rules."))
		}),
		permissionEditorList(sheet, rules, cursor.Index),
	)
})
