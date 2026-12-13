package components

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type EditorStyles struct {
	Primary   style.Style
	Secondary style.Style
	Muted     style.Style
	Warn      style.Style
}

type SandboxConfigEditorStyles struct {
	EditorStyles
	ResolvedStyles
	Column, Wrap, InputRow, Input style.Style
}

func NewSandboxConfigEditorStyles(s *theme.Scheme) SandboxConfigEditorStyles {
	c := styles.NewCommon(s)
	pre := style.WhiteSpacePre
	heading := style.S().Foreground(s.Color.Icon.Primary).
		Bold(true).
		WhiteSpace(pre)
	muted, secondary := c.Muted.WhiteSpace(pre), c.Secondary.WhiteSpace(pre)

	return SandboxConfigEditorStyles{
		Input: style.S().Flex(1),
		InputRow: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			AlignItems(style.AlignCenter).
			Width(style.Pct(100)),
		EditorStyles: EditorStyles{Primary: heading, Secondary: secondary, Muted: muted, Warn: c.Warning.Bold(true)},
		ResolvedStyles: ResolvedStyles{
			Heading:     heading,
			PrimaryText: c.Primary.WhiteSpace(pre),
			Secondary:   secondary,
			Muted:       muted,
			Accent:      c.Accent.WhiteSpace(pre),
			Success:     c.Success.WhiteSpace(pre),
			Warn:        c.Warning.WhiteSpace(pre),
			Danger:      c.Error.WhiteSpace(pre),
		},
		Column: c.Column.Width(style.Pct(100)), Wrap: c.Muted.OverflowWrap(style.OverflowWrapAnywhere),
	}
}

type ResolvedStyles struct {
	Heading     style.Style
	PrimaryText style.Style
	Secondary   style.Style
	Muted       style.Style
	Accent      style.Style
	Success     style.Style
	Warn        style.Style
	Danger      style.Style
}

func (s ResolvedStyles) styleFor(role sandboxLineRole) style.Style {
	switch role {
	case lineHeading:
		return s.Heading
	case linePrimaryText:
		return s.PrimaryText
	case lineMuted:
		return s.Muted
	case lineAccent:
		return s.Accent
	case lineSuccess:
		return s.Success
	case lineWarn:
		return s.Warn
	case lineDanger:
		return s.Danger
	default:
		return s.Secondary
	}
}

// SandboxConfigEditorProps defines the properties for the SandboxConfigEditor component.
type SandboxConfigEditorProps struct {
	Response api.SandboxResponse
	// SessionMode is the backend the active session actually runs under; the
	// stored default mode only applies to sessions created after a change.
	SessionMode api.SandboxMode
	// LockedKnobs holds, per scope, the knobs the user cannot change from that
	// scope because the opposite scope (or the workspace trust floor) already
	// pins them via the monotonic merge rules. The scope a knob was set in is
	// never locked to itself, and the Global scope is never locked at all, so
	// a lock can always be undone where it was written.
	LockedKnobs map[api.PermissionScope]map[SandboxPolicyKnob]string
	// Saving marks an in-flight settings write; it renders inline in the tab
	// strip so toggling never shifts rows vertically.
	Saving       bool
	ErrorMessage string
	// OnSetMode requests a new default backend for the scope ("" clears the
	// override so the scope inherits).
	OnSetMode func(scope api.PermissionScope, mode api.SandboxMode)
	// OnToggleKnob requests setting one boolean posture knob; a nil value
	// clears the override so the scope inherits again.
	OnToggleKnob func(scope api.PermissionScope, knob SandboxPolicyKnob, value *bool)
	// OnAddExcluded requests appending one excludedCommands pattern.
	OnAddExcluded func(scope api.PermissionScope, pattern string)
	// OnEditExcluded requests replacing one excludedCommands pattern in place.
	OnEditExcluded func(scope api.PermissionScope, oldPattern, newPattern string)
	// OnRemoveExcluded requests deleting one excludedCommands pattern.
	OnRemoveExcluded func(scope api.PermissionScope, pattern string)
	OnClose          func()
	OnClearError     func()
}

// SandboxConfigEditor is a 3-tab interactive sandbox.json configuration manager.
var SandboxConfigEditor = kx.FC("SandboxConfigEditor", func(props SandboxConfigEditorProps) kx.Node {
	sheet := styles.Use(NewSandboxConfigEditorStyles)
	winSize := term.UseViewportSize()

	scopeIndex, setScopeIndex := kx.UseState(0) // 0: Project, 1: Global
	activeScope := api.ScopeProject
	scopeTitle := "Project"
	scopeSettings := props.Response.Project

	if scopeIndex() == 1 {
		activeScope = api.ScopeGlobal
		scopeTitle = "Global"
		scopeSettings = props.Response.Global
	}

	var contentWidth int
	if winSize.Width > 0 {
		contentWidth = max(int(winSize.Width)-6, 24)
	}
	truncate := func(s string) string {
		if contentWidth <= 0 {
			return s
		}
		out, _ := strutils.TruncateLine(s, contentWidth, "…")

		return out
	}
	row := func(st style.Style, text string) kx.Node {
		if text == "" {
			text = " "
		}

		return term.Box(term.BoxProps{}, term.Span.Style(st, kx.Text(truncate(text))))
	}
	page := SandboxPageProps{
		SandboxConfigEditorProps: props,
		Scope:                    activeScope,
		Title:                    scopeTitle,
		Settings:                 scopeSettings,

		Row:    row,
		Width:  contentWidth,
		Height: int(winSize.Height),
		ChangeScope: func() {
			setScopeIndex(1 - scopeIndex())

			if props.OnClearError != nil {
				props.OnClearError()
			}
		},
	}

	return uicomponents.Tabs.Props(
		uicomponents.TabsProps{
			Header:      row(sheet.Primary, "Sandbox"),
			Error:       props.ErrorMessage,
			ArrowKeys:   true,
			SwitchHint:  "←/→",
			SwitchLabel: "Tab",
			Numbered:    true,
			OnChange: func(int) {
				if props.OnClearError != nil {
					props.OnClearError()
				}
			},
			FooterActions: []uicomponents.KeyAction{
				{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: props.OnClose},
			},
			Tabs: []uicomponents.Tab{
				{
					Label:   "Policy",
					Meta:    sandboxTabMeta(sandboxTabPolicy, scopeTitle, props.Saving),
					Content: func() kx.Node { return SandboxPolicyPage.Props(page) },
				},
				{
					Label:   fmt.Sprintf("Exclusions (%d)", len(scopeSettings.ExcludedCommands)),
					Meta:    sandboxTabMeta(sandboxTabExcluded, scopeTitle, props.Saving),
					Content: func() kx.Node { return SandboxExcludedPage.Props(page) },
				},
				{
					Label:   "Effective",
					Meta:    sandboxTabMeta(sandboxTabResolved, scopeTitle, props.Saving),
					Content: func() kx.Node { return SandboxEffectivePage.Props(page) },
				},
			},
		},
	)
})

type SandboxPageProps struct {
	SandboxConfigEditorProps
	Scope    api.PermissionScope
	Title    string
	Settings api.SandboxSettings

	Row           func(style.Style, string) kx.Node
	Width, Height int
	ChangeScope   func()
}

var SandboxPolicyPage = kx.FC("SandboxPolicyPage", func(props SandboxPageProps) kx.Node {
	scopeSettings, activeScope := props.Settings, props.Scope
	activeLocked := props.LockedKnobs[activeScope]
	policyRows := sandboxPolicyRows()
	cursor := uicomponents.UseCursor(len(policyRows), 0)
	cur := cursor.Index
	actions := props.actions(cursor)
	row := policyRows[cur]
	update := func(reset bool) {
		if row.knob == "" {
			if props.OnSetMode != nil {
				var mode api.SandboxMode
				if !reset {
					mode = nextSandboxMode(scopeSettings.Mode, props.Response.Effective.Mode)
				}
				props.OnSetMode(activeScope, mode)
			}

			return
		}

		if activeLocked[row.knob] != "" || props.OnToggleKnob == nil {
			return
		}
		var value *bool

		if !reset {
			base := cmp.Or(knobValue(scopeSettings, row.knob), knobValue(props.Response.Effective, row.knob))
			if base == nil {
				return
			}
			next := !*base
			value = &next
		}
		props.OnToggleKnob(activeScope, row.knob, value)
	}
	actions = append(actions, []uicomponents.KeyAction{
		{Keys: []string{"space", "enter", "t"}, Label: "Toggle", OnPress: func() { update(false) }},
		{Keys: []string{"x", "X", "backspace", "delete"}, Label: "Reset", OnPress: func() { update(true) }},
	}...)
	uicomponents.UseTabChrome(uicomponents.TabChrome{Actions: actions})

	return SandboxPolicyTab.Props(SandboxPolicyTabProps{
		ScopeTitle:    props.Title,
		ScopeSettings: scopeSettings,
		Effective:     props.Response.Effective,
		SessionMode:   props.SessionMode,
		Availability:  props.Response.Availability,
		Restricted:    props.Response.Restricted,
		Locked:        activeLocked,
		Cursor:        cur,

		Row: props.Row,
	})
})

type SandboxPolicyTabProps struct {
	ScopeTitle    string
	ScopeSettings api.SandboxSettings
	Effective     api.SandboxSettings
	SessionMode   api.SandboxMode
	Availability  api.SandboxAvailability
	Restricted    bool
	Locked        map[SandboxPolicyKnob]string
	Cursor        int

	Row func(style.Style, string) kx.Node
}

var SandboxPolicyTab = kx.FC("SandboxPolicyTab", func(p SandboxPolicyTabProps) kx.Node {
	palette := styles.Use(NewSandboxConfigEditorStyles)
	sheet := palette.EditorStyles
	wrapColumn := func(text string, indent int) kx.Node {
		return term.Box.Style(
			palette.Column.PaddingLeft(indent), term.Span.Style(palette.Wrap, kx.Text(text)))
	}

	session := "none"
	if p.SessionMode != "" {
		session = fmt.Sprintf("%s sandbox (mode edits apply to new sessions)", p.SessionMode)
	}

	backend := uicomponents.KVItem{
		Label: "Host backend",
		Value: "⚠ unavailable — sessions run with local isolation",
		Tone:  uicomponents.ToneWarning,
	}
	if p.Availability.Available {
		backend.Value = "✔ " + p.Availability.Backend + " available"
		backend.Tone = uicomponents.ToneSuccess
	} else if p.Availability.Backend != "" {
		backend.Value = "⚠ " + p.Availability.Backend + " unavailable"
	}

	trust := uicomponents.KVItem{Label: "Workspace trust", Value: "✔ trusted", Tone: uicomponents.ToneSuccess}
	if p.Restricted {
		trust.Value = "⚠ untrusted (unsandboxed execution disabled)"
		trust.Tone = uicomponents.ToneWarning
	}
	rows := sandboxPolicyRows()
	selectedRow := rows[p.Cursor]

	detail := p.Row(sheet.Muted, "  key: "+selectedRow.key)
	if p.Locked[selectedRow.knob] != "" {
		detail = wrapColumn(
			"key: "+selectedRow.key+" · locked: edit that scope (s) or its pinning setting to change this",
			2,
		)
	}

	return kx.Fragment(
		uicomponents.KVList.Props(
			uicomponents.KVListProps{
				MinLabelWidth: 17,
				Items:         []uicomponents.KVItem{{Label: "Active session", Value: session}, backend},
			},
		),
		kx.If(
			!p.Availability.Available && p.Availability.Error != "",
			func() kx.Node { return p.Row(sheet.Muted, "  error: "+p.Availability.Error) },
		),
		kx.If(
			!p.Availability.Available && p.Availability.Remediation != "",
			func() kx.Node { return wrapColumn("Fix: "+p.Availability.Remediation, 0) },
		),
		uicomponents.KVList.Props(uicomponents.KVListProps{MinLabelWidth: 17, Items: []uicomponents.KVItem{trust}}),
		p.Row(sheet.Muted, ""),
		p.Row(sheet.Muted, policyRowText("Setting", "Effective", p.ScopeTitle+" override")),
		kx.Map(rows, func(r sandboxPolicyRow, i int) kx.Node {
			selected := p.Cursor == i

			rowStyle := sheet.Secondary
			if selected {
				rowStyle = sheet.Primary
			}

			var effectiveCell, overrideCell string

			if r.knob == "" {
				effMode := p.Effective.Mode
				if effMode == "" {
					effMode = api.SandboxLocal
				}
				effectiveCell = "● " + string(effMode)
			} else {
				eff := knobValue(p.Effective, r.knob)

				effectiveCell = "○ off"
				if eff != nil && *eff {
					effectiveCell = "● on"
				}
			}

			if reason, locked := p.Locked[r.knob]; locked {
				overrideCell = "🔒 locked (" + reason + ")"
			} else if r.knob == "" {
				if p.ScopeSettings.Mode != "" {
					overrideCell = string(p.ScopeSettings.Mode)
				} else {
					overrideCell = "inherited"
				}
			} else if val := knobValue(p.ScopeSettings, r.knob); val != nil {
				overrideCell = fmt.Sprintf("%v", *val)
			} else {
				overrideCell = "inherited"
			}

			mark := "  "
			if selected {
				mark = "❯ "
			}

			return p.Row(rowStyle, mark+policyRowText(r.label, effectiveCell, overrideCell))
		}),
		p.Row(sheet.Muted, ""),
		wrapColumn(selectedRow.desc, 2),
		detail,
	)
})

var SandboxExcludedPage = kx.FC("SandboxExcludedPage", func(props SandboxPageProps) kx.Node {
	scopeTitle, activeScope := props.Title, props.Scope
	sheet := styles.Use(NewSandboxConfigEditorStyles)
	excluded := props.Settings.ExcludedCommands
	inherited := props.Response.Global.ExcludedCommands
	effExclusionsOff := knobValue(props.Response.Effective, KnobAllowUnsandboxed) != nil &&
		!*knobValue(props.Response.Effective, KnobAllowUnsandboxed)
	inInput, setInInput := kx.UseState(false)
	editing, setEditing := kx.UseState("") // non-empty while editing a pattern in place
	inputText, setInputText := kx.UseState("")
	localError, setLocalError := kx.UseState("")

	inputRef := kx.UseRef[dom.Element](nil)
	trail.UseFocus(inputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  inInput(),
	})
	clearError := func() {
		setLocalError("")

		if props.OnClearError != nil {
			props.OnClearError()
		}
	}
	cursor := uicomponents.UseCursor(len(excluded), 0)
	cur := cursor.Index
	actions := props.actions(cursor)
	open := func(pattern string) {
		setEditing(pattern)
		setInputText(pattern)
		setInInput(true)
		clearError()
	}
	actions = append(actions, []uicomponents.KeyAction{
		{Keys: []string{"a", "A"}, Label: "Add", OnPress: func() { open("") }},
		{
			Keys:     []string{"e", "E"},
			Label:    "Edit",
			Disabled: len(excluded) == 0,
			OnPress:  func() { open(excluded[cur]) },
		},
		{
			Keys:     []string{"d", "D", "backspace", "delete"},
			Label:    "Delete",
			Disabled: len(excluded) == 0,
			OnPress: func() {
				if props.OnRemoveExcluded != nil {
					props.OnRemoveExcluded(activeScope, excluded[cur])
				}
			},
		},
	}...)
	uicomponents.UseTabChrome(
		uicomponents.TabChrome{
			Actions:          actions,
			Error:            localError(),
			LockKeys:         inInput(),
			OverrideBindings: []uicomponents.KeyBinding{{Key: "enter", Label: "Save"}, {Key: "esc", Label: "Cancel"}},
		},
	)
	listHeight := max(props.Height-12, 5)
	start, end := windowIndex(cur, len(excluded), listHeight)
	body := SandboxExcludedTab.Props(SandboxExcludedTabProps{
		ScopeTitle:  scopeTitle,
		Excluded:    excluded,
		Inherited:   inherited,
		ShowInherit: activeScope == api.ScopeProject && len(inherited) > 0,
		Cursor:      cur,
		Start:       start,
		End:         end,
		WarnOff:     effExclusionsOff,

		Row: props.Row,
	})
	var prompt kx.Node

	if inInput() {
		inputTitle := fmt.Sprintf("Add excluded command pattern (%s):", scopeTitle)
		if editing() != "" {
			inputTitle = fmt.Sprintf("Edit excluded command pattern (%s):", scopeTitle)
		}
		prompt = kx.Fragment(
			term.Box(term.BoxProps{}, term.Span.Style(sheet.Primary, kx.Text(inputTitle))),
			term.Box.Style(
				sheet.InputRow,
				term.Span.Style(sheet.Primary, kx.Text("❯ ")),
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

							pattern := strings.TrimSpace(inputText())
							if pattern == "" {
								setLocalError("Pattern must not be empty")
								return
							}

							if strings.ContainsAny(pattern, "\n\r") {
								setLocalError("Pattern must be a single line")
								return
							}

							if editing() != "" {
								if pattern != editing() {
									if containsPattern(excluded, pattern) {
										setLocalError("Another exclusion already uses that pattern")
										return
									}

									if props.OnEditExcluded != nil {
										props.OnEditExcluded(activeScope, editing(), pattern)
									}
								}
							} else {
								if containsPattern(excluded, pattern) {
									setLocalError("That pattern is already excluded")
									return
								}

								if props.OnAddExcluded != nil {
									props.OnAddExcluded(activeScope, pattern)
								}
							}
							setInInput(false)
							setEditing("")
							setInputText("")
						case ke.MatchString("esc", "escape"):
							ke.PreventDefault()
							ke.StopPropagation()
							clearError()
							setInInput(false)
							setEditing("")
							setInputText("")
						}
					},
				}),
			),
			term.Box(term.BoxProps{}, term.Span.Style(sheet.EditorStyles.Muted,
				kx.Text("Examples: git commit *, docker build *, make release"))),
		)
	}

	return kx.Fragment(body, prompt)
})

type SandboxExcludedTabProps struct {
	ScopeTitle  string
	Excluded    []string
	Inherited   []string
	ShowInherit bool
	Cursor      int
	Start       int
	End         int
	WarnOff     bool

	Row func(style.Style, string) kx.Node
}

var SandboxExcludedTab = kx.FC("SandboxExcludedTab", func(p SandboxExcludedTabProps) kx.Node {
	sheet := styles.Use(NewSandboxConfigEditorStyles).EditorStyles

	return kx.Fragment(
		kx.If(p.WarnOff, func() kx.Node {
			return p.Row(
				sheet.Warn,
				`⚠ Inactive: "Allow unsandboxed" is off, so excluded commands still run sandboxed.`,
			)
		}),
		p.Row(sheet.Secondary, fmt.Sprintf("Excluded commands — %s (%d)", p.ScopeTitle, len(p.Excluded))),
		kx.If(len(p.Excluded) == 0, func() kx.Node {
			return p.Row(sheet.Secondary, `No excluded commands. Press a to add one (e.g. "git commit *").`)
		}),
		kx.If(p.Start > 0, func() kx.Node {
			return p.Row(sheet.Muted, fmt.Sprintf("  ↑ %d more", p.Start))
		}),
		kx.Map(p.Excluded[p.Start:p.End], func(pattern string, i int) kx.Node {
			if p.Start+i == p.Cursor {
				return p.Row(sheet.Primary, "❯ "+pattern)
			}

			return p.Row(sheet.Secondary, "  "+pattern)
		}),
		kx.If(p.End < len(p.Excluded), func() kx.Node {
			return p.Row(sheet.Muted, fmt.Sprintf("  ↓ %d more", len(p.Excluded)-p.End))
		}),
		kx.If(p.ShowInherit, func() kx.Node {
			return kx.Fragment(
				p.Row(sheet.Muted, ""),
				p.Row(
					sheet.Muted,
					fmt.Sprintf("Inherited from Global (%d) — press s to edit Global", len(p.Inherited)),
				),
				kx.Map(
					p.Inherited,
					func(pattern string, _ int) kx.Node { return p.Row(sheet.Muted, "  "+pattern) },
				),
			)
		}),
	)
})

var SandboxEffectivePage = kx.FC("SandboxEffectivePage", func(props SandboxPageProps) kx.Node {
	offset, setOffset := kx.UseState(0)
	resolvedContent := resolvedLines(props.Response)
	const reserved = 7

	viewport := 22
	if props.Height > 0 {
		viewport = max(props.Height-reserved, 4)
	}
	maxOffset := max(0, len(resolvedContent)-viewport)
	pos := min(offset(), maxOffset)
	move := func(delta int) { setOffset(max(0, min(maxOffset, pos+delta))) }
	actions := sandboxMoveActions(move, "Scroll")
	actions = append(actions, []uicomponents.KeyAction{
		{Keys: []string{"pgup"}, Hint: "pgup/pgdn", Label: "Page", OnPress: func() { move(-viewport) }},
		{Keys: []string{"pgdown", "space"}, OnPress: func() { move(viewport) }},
		{Keys: []string{"g"}, OnPress: func() { setOffset(0) }},
		{Keys: []string{"G", "shift+g"}, OnPress: func() { setOffset(maxOffset) }},
	}...)
	uicomponents.UseTabChrome(uicomponents.TabChrome{Actions: actions})

	return SandboxResolvedTab.Props(SandboxResolvedTabProps{
		Lines:        resolvedContent,
		Pos:          pos,
		End:          min(len(resolvedContent), pos+viewport),
		Total:        len(resolvedContent),
		ContentWidth: props.Width,

		Row: props.Row,
	})
})

type SandboxResolvedTabProps struct {
	Lines        []sandboxLine
	Pos          int
	End          int
	Total        int
	ContentWidth int

	Row func(style.Style, string) kx.Node
}

var SandboxResolvedTab = kx.FC("SandboxResolvedTab", func(p SandboxResolvedTabProps) kx.Node {
	sheet := styles.Use(NewSandboxConfigEditorStyles).ResolvedStyles

	return kx.Fragment(
		kx.Map(p.Lines[p.Pos:p.End], func(line sandboxLine, _ int) kx.Node {
			if len(line.spans) == 0 {
				return p.Row(sheet.Muted, "")
			}

			return term.Box(
				term.BoxProps{},
				kx.Map(truncateSandboxSpans(line.spans, p.ContentWidth), func(span sandboxSpan, _ int) kx.Node {
					return term.Span.Style(sheet.styleFor(span.role), kx.Text(span.text))
				}),
			)
		}),
		kx.If(p.Total > p.End-p.Pos, func() kx.Node {
			return p.Row(sheet.Muted, fmt.Sprintf("lines %d-%d of %d", p.Pos+1, p.End, p.Total))
		}),
	)
})

// SandboxPolicyKnob identifies one boolean sandbox.json posture toggle.
type SandboxPolicyKnob string

const (
	// KnobFailIfUnavailable toggles hard failure when kernel sandboxing is absent.
	KnobFailIfUnavailable SandboxPolicyKnob = "failIfUnavailable"
	// KnobAllowUnsandboxed toggles per-command unsandboxed execution.
	KnobAllowUnsandboxed SandboxPolicyKnob = "allowUnsandboxed"
	// KnobAutoAllowBash toggles auto-approval of safe sandboxed bash plans.
	KnobAutoAllowBash SandboxPolicyKnob = "autoAllowBash"
)

type sandboxEditorTab int

const (
	sandboxTabPolicy sandboxEditorTab = iota
	sandboxTabExcluded
	sandboxTabResolved
)

// sandboxPolicyRow describes one row of the aligned policy table.
type sandboxPolicyRow struct {
	knob  SandboxPolicyKnob // "" for the mode row
	label string
	key   string
	desc  string
}

func sandboxPolicyRows() []sandboxPolicyRow {
	return []sandboxPolicyRow{
		{
			label: "Default mode",
			key:   "mode",
			desc:  "Default isolation backend for new sessions. The active session keeps its own backend.",
		},
		{
			knob:  KnobFailIfUnavailable,
			label: "Fail if unavailable",
			key:   "failIfUnavailable",
			desc: "Fail session creation instead of silently degrading to local isolation when kernel " +
				"sandboxing is unavailable.",
		},
		{
			knob:  KnobAllowUnsandboxed,
			label: "Allow unsandboxed",
			key:   "allowUnsandboxed",
			desc:  "Allow unsandboxed command execution (bypass_sandbox, excludedCommands, ! prompt).",
		},
		{
			knob:  KnobAutoAllowBash,
			label: "Auto-allow safe bash",
			key:   "autoAllowBash",
			desc:  "Auto-approve safe sandboxed bash plans in default and accept-edits modes.",
		},
	}
}

func knobValue(settings api.SandboxSettings, knob SandboxPolicyKnob) *bool {
	switch knob {
	case KnobFailIfUnavailable:
		return settings.FailIfUnavailable
	case KnobAllowUnsandboxed:
		return settings.AllowUnsandboxed
	case KnobAutoAllowBash:
		return settings.AutoAllowBash
	default:
		return nil
	}
}

// nextSandboxMode cycles the scope's mode override native -> local -> inherit.
func nextSandboxMode(current api.SandboxMode, effective api.SandboxMode) api.SandboxMode {
	switch current {
	case "":
		return api.SandboxNative
	case api.SandboxNative:
		return api.SandboxLocal
	case api.SandboxLocal:
		return ""
	default:
		if effective == api.SandboxNative {
			return api.SandboxLocal
		}

		return api.SandboxNative
	}
}

func sandboxTabMeta(active sandboxEditorTab, scopeTitle string, saving bool) string {
	var metaParts []string

	if active != sandboxTabResolved {
		projectLabel, globalLabel := "Project", "[Global]"
		if scopeTitle == "Project" {
			projectLabel, globalLabel = "[Project]", "Global"
		}
		metaParts = append(metaParts, "scope: "+projectLabel+" · "+globalLabel)
	}

	if saving {
		metaParts = append(metaParts, "saving…")
	}

	return strings.Join(metaParts, "  · ")
}

// windowIndex returns the half-open [start, end) slice of count rows that a
// viewport of the given size should display so the cursor row stays visible.
func windowIndex(cur, count, size int) (start, end int) {
	if size < 1 {
		size = 1
	}

	if count <= size {
		return 0, count
	}
	start = max(min(cur-size/2, count-size), 0)

	return start, start + size
}

func sandboxMoveActions(move func(int), moveLabel string) []uicomponents.KeyAction {
	return []uicomponents.KeyAction{
		{Keys: []string{"up", "k", "ctrl+p"}, Hint: "↑/↓", Label: moveLabel, OnPress: func() { move(-1) }},
		{Keys: []string{"down", "j", "ctrl+n"}, OnPress: func() { move(1) }},
	}
}

func (p SandboxPageProps) actions(cursor uicomponents.Cursor) []uicomponents.KeyAction {
	return append(
		[]uicomponents.KeyAction{
			{Keys: []string{"s"}, Label: "Scope", OnPress: func() { cursor.Set(0); p.ChangeScope() }},
		},
		sandboxMoveActions(cursor.Move, "Move")...)
}

func containsPattern(patterns []string, pattern string) bool {
	return slices.Contains(patterns, pattern)
}

const policyLabelCol = 22

// policyRowText joins one policy table row with fixed column offsets.
func policyRowText(label, effective, override string) string {
	return fmt.Sprintf("%-*s%-14s%s", policyLabelCol, label, effective, override)
}

type sandboxLineRole int

const (
	lineSecondary sandboxLineRole = iota
	lineHeading
	linePrimaryText
	lineMuted
	lineAccent
	lineSuccess
	lineWarn
	lineDanger
)

type sandboxSpan struct {
	text string
	role sandboxLineRole
}

type sandboxLine struct {
	spans []sandboxSpan
}

func resolvedKVLine(label, value string, valRole sandboxLineRole) sandboxLine {
	return sandboxLine{
		spans: []sandboxSpan{
			{text: fmt.Sprintf("%-*s", policyLabelCol, label), role: lineSecondary},
			{text: value, role: valRole},
		},
	}
}

func boolOnOffRole(v *bool, onRole sandboxLineRole) (string, sandboxLineRole) {
	if v != nil && *v {
		return "on", onRole
	}

	return "off", lineMuted
}

// resolvedLines renders the full effective posture for the read-only
// Effective tab: posture summary plus the canonical filesystem rules. Paths
// are home-shortened and empty lists collapse onto one line.
func resolvedLines(resp api.SandboxResponse) []sandboxLine {
	eff := resp.Effective
	lines := []sandboxLine{
		{spans: []sandboxSpan{{text: "Posture", role: lineHeading}}},
		{},
	}

	mode := eff.Mode
	if mode == "" {
		mode = api.SandboxLocal
	}

	modeRole := lineSuccess
	if mode != api.SandboxNative {
		modeRole = lineWarn
	}

	failVal, failRole := boolOnOffRole(eff.FailIfUnavailable, lineSuccess)
	unsandboxedVal, unsandboxedRole := boolOnOffRole(eff.AllowUnsandboxed, lineWarn)
	autoBashVal, autoBashRole := boolOnOffRole(eff.AutoAllowBash, lineSuccess)

	lines = append(lines,
		resolvedKVLine("Mode:", string(mode), modeRole),
		resolvedKVLine("Fail if unavailable:", failVal, failRole),
		resolvedKVLine("Allow unsandboxed:", unsandboxedVal, unsandboxedRole),
		resolvedKVLine("Auto-allow bash:", autoBashVal, autoBashRole),
	)

	netMode := eff.Network.Mode
	if netMode == "" {
		netMode = api.SandboxNetworkOpen
	}
	netRole := lineWarn

	switch netMode {
	case api.SandboxNetworkDisabled:
		netRole = lineSuccess
	case api.SandboxNetworkAllowlist:
		netRole = lineAccent
	}

	lines = append(lines, resolvedKVLine("Network:", string(netMode), netRole))
	for _, d := range eff.Network.AllowedDomains {
		lines = append(lines, sandboxLine{spans: []sandboxSpan{
			{text: "  allow ", role: lineSuccess},
			{text: d, role: linePrimaryText},
		}})
	}

	for _, d := range eff.Network.DeniedDomains {
		lines = append(lines, sandboxLine{spans: []sandboxSpan{
			{text: "  deny ", role: lineDanger},
			{text: d, role: linePrimaryText},
		}})
	}

	if len(eff.ExcludedCommands) == 0 {
		lines = append(lines, resolvedKVLine("Excluded commands:", "none", lineMuted))
	} else {
		lines = append(lines, sandboxLine{spans: []sandboxSpan{
			{text: fmt.Sprintf("%-*s", policyLabelCol, "Excluded commands:"), role: lineSecondary},
			{text: fmt.Sprintf("%d", len(eff.ExcludedCommands)), role: lineWarn},
			{text: " (union of scopes)", role: lineMuted},
		}})
		for _, pattern := range eff.ExcludedCommands {
			lines = append(lines, sandboxLine{spans: []sandboxSpan{
				{text: "  " + pattern, role: lineWarn},
			}})
		}
	}

	lines = append(lines,
		sandboxLine{},
		sandboxLine{spans: []sandboxSpan{{text: "Filesystem", role: lineHeading}}},
		sandboxLine{},
		resolvedKVLine("Working directory:", format.ShortenHomePath(resp.ResolvedPaths.WorkDir), lineAccent),
	)

	sections := []struct {
		title string
		paths []string
		role  sandboxLineRole
	}{
		{title: "Allow write", paths: resp.ResolvedPaths.AllowWrite, role: lineSuccess},
		{title: "Deny write", paths: resp.ResolvedPaths.DenyWrite, role: lineDanger},
		{title: "Deny read", paths: resp.ResolvedPaths.DenyRead, role: lineDanger},
		{title: "Allow read", paths: resp.ResolvedPaths.AllowRead, role: lineSuccess},
	}
	for _, sec := range sections {
		if len(sec.paths) == 0 {
			lines = append(lines, resolvedKVLine(sec.title+":", "none", lineMuted))
			continue
		}

		lines = append(lines, resolvedKVLine(sec.title+":", fmt.Sprintf("%d", len(sec.paths)), sec.role))
		for _, path := range sec.paths {
			lines = append(lines, sandboxLine{spans: []sandboxSpan{
				{text: "  " + format.ShortenHomePath(path), role: sec.role},
			}})
		}
	}

	return lines
}

func truncateSandboxSpans(spans []sandboxSpan, maxBytes int) []sandboxSpan {
	if maxBytes <= 0 {
		return spans
	}

	total := 0
	for _, sp := range spans {
		total += len(sp.text)
	}

	if total <= maxBytes {
		return spans
	}
	out := make([]sandboxSpan, 0, len(spans))

	used := 0
	for _, sp := range spans {
		if used+len(sp.text) <= maxBytes {
			out = append(out, sp)
			used += len(sp.text)

			continue
		}

		rem := maxBytes - used
		if rem <= 0 {
			out = append(out, sandboxSpan{text: "…", role: sp.role})
		} else {
			prefix, _ := strutils.TruncateBytes(sp.text, rem)
			out = append(out, sandboxSpan{text: prefix + "…", role: sp.role})
		}

		break
	}

	return out
}
