package components

import (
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

// SettingsConfigEditorStyles holds themed styles for SettingsConfigEditor.
type SettingsConfigEditorStyles struct {
	EditorStyles
	ResolvedStyles
	Column, Wrap, InputRow, Input style.Style
}

// NewSettingsConfigEditorStyles constructs the stylesheet for SettingsConfigEditor.
func NewSettingsConfigEditorStyles(s *theme.Scheme) SettingsConfigEditorStyles {
	c := styles.NewCommon(s)
	pre := style.WhiteSpacePre
	heading := style.S().Foreground(s.Color.Icon.Primary).
		Bold(true).
		WhiteSpace(pre)
	muted := c.Muted.WhiteSpace(pre)
	secondary := c.Secondary.WhiteSpace(pre)

	return SettingsConfigEditorStyles{
		Input: style.S().Flex(1),
		InputRow: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			AlignItems(style.AlignCenter).
			Width(style.Pct(100)),
		EditorStyles: EditorStyles{
			Primary:   heading,
			Secondary: secondary,
			Muted:     muted,
			Warn:      c.Warning.Bold(true),
		},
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
		Column: c.Column.Width(style.Pct(100)),
		Wrap:   c.Muted.OverflowWrap(style.OverflowWrapAnywhere),
	}
}

// SettingsConfigEditorProps defines the properties for SettingsConfigEditor.
type SettingsConfigEditorProps struct {
	Response     api.SettingsResponse
	Saving       bool
	ErrorMessage string
	OnPatch      func(req api.UpdateSettingsRequest)
	OnClose      func()
	OnClearError func()
}

// SettingsConfigEditor is a 4-tab interactive settings.json configuration editor.
var SettingsConfigEditor = kx.FC("SettingsConfigEditor", func(props SettingsConfigEditorProps) kx.Node {
	sheet := styles.Use(NewSettingsConfigEditorStyles)
	winSize := term.UseViewportSize()

	scopeIndex, setScopeIndex := kx.UseState(0) // 0: Project, 1: Global
	activeScope := api.ScopeProject
	scopeTitle := "Project"
	scopeDoc := props.Response.Project
	scopePath := props.Response.Paths.Project

	if scopeIndex() == 1 {
		activeScope = api.ScopeGlobal
		scopeTitle = "Global"
		scopeDoc = props.Response.Global
		scopePath = props.Response.Paths.Global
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

	var appendCount int
	if scopeDoc.Prompts != nil {
		appendCount = len(scopeDoc.Prompts.Append)
	}

	page := SettingsPageProps{
		SettingsConfigEditorProps: props,
		Scope:                     activeScope,
		Title:                     scopeTitle,
		ScopePath:                 scopePath,
		Doc:                       scopeDoc,
		Row:                       row,
		Width:                     contentWidth,
		Height:                    int(winSize.Height),
		ChangeScope: func() {
			setScopeIndex(1 - scopeIndex())

			if props.OnClearError != nil {
				props.OnClearError()
			}
		},
	}

	return uicomponents.Tabs.Props(uicomponents.TabsProps{
		Header:      row(sheet.Primary, "Settings"),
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
				Label:   "General",
				Meta:    settingsTabMeta(settingsTabGeneral, scopeTitle, props.Saving),
				Content: func() kx.Node { return SettingsGeneralPage.Props(page) },
			},
			{
				Label:   "Prompts",
				Meta:    settingsTabMeta(settingsTabPrompts, scopeTitle, props.Saving),
				Content: func() kx.Node { return SettingsPromptsPage.Props(page) },
			},
			{
				Label:   fmt.Sprintf("Instructions (%d)", appendCount),
				Meta:    settingsTabMeta(settingsTabInstructions, scopeTitle, props.Saving),
				Content: func() kx.Node { return SettingsInstructionsPage.Props(page) },
			},
			{
				Label:   "Effective",
				Meta:    settingsTabMeta(settingsTabEffective, scopeTitle, props.Saving),
				Content: func() kx.Node { return SettingsEffectivePage.Props(page) },
			},
		},
	})
})

// SettingsPageProps passes active scope context and render helpers to each tab page.
type SettingsPageProps struct {
	SettingsConfigEditorProps
	Scope         api.PermissionScope
	Title         string
	ScopePath     string
	Doc           api.Settings
	Row           func(style.Style, string) kx.Node
	Width, Height int
	ChangeScope   func()
}

// SettingsGeneralPage coordinates attribution and global CLI tip preferences.
var SettingsGeneralPage = kx.FC("SettingsGeneralPage", func(props SettingsPageProps) kx.Node {
	sheet := styles.Use(NewSettingsConfigEditorStyles)
	rows := settingsGeneralRows()
	cursor := uicomponents.UseCursor(len(rows), 0)
	cur := cursor.Index
	selected := rows[cur]

	inInput, setInInput := kx.UseState(false)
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

	isTipsOnProject := selected.id == generalTips && props.Scope != api.ScopeGlobal

	submitPatch := func(req api.UpdateSettingsRequest) {
		if props.OnPatch != nil {
			props.OnPatch(req)
		}
	}

	toggleRow := func() {
		if isTipsOnProject {
			return
		}

		clearError()

		switch selected.id {
		case generalCommit:
			next := toggleAttributionValue(
				scopeCommitValue(props.Doc),
				effectiveCommitValue(props.Response.Effective),
				props.Response.Defaults.CommitAttribution,
			)
			submitPatch(api.UpdateSettingsRequest{
				Scope:       props.Scope,
				Attribution: &api.AttributionPatch{Commit: api.PatchSet(next)},
			})
		case generalPR:
			next := toggleAttributionValue(
				scopePRValue(props.Doc),
				effectivePRValue(props.Response.Effective),
				props.Response.Defaults.PRAttribution,
			)
			submitPatch(api.UpdateSettingsRequest{
				Scope:       props.Scope,
				Attribution: &api.AttributionPatch{PR: api.PatchSet(next)},
			})
		case generalTips:
			next := !props.Response.Effective.CLI.TipsEnabled()
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Tips: api.PatchSet(next)},
			})
		}
	}

	resetRow := func() {
		if isTipsOnProject {
			return
		}

		clearError()

		switch selected.id {
		case generalCommit:
			submitPatch(api.UpdateSettingsRequest{
				Scope:       props.Scope,
				Attribution: &api.AttributionPatch{Commit: api.PatchReset[string]()},
			})
		case generalPR:
			submitPatch(api.UpdateSettingsRequest{
				Scope:       props.Scope,
				Attribution: &api.AttributionPatch{PR: api.PatchReset[string]()},
			})
		case generalTips:
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Tips: api.PatchReset[bool]()},
			})
		}
	}

	openEdit := func() {
		if selected.id == generalTips {
			return
		}

		clearError()
		setInputText(initialAttributionEdit(selected.id, props.Doc, props.Response))
		setInInput(true)
	}

	actions := props.actions(cursor)
	actions = append(actions,
		uicomponents.KeyAction{
			Keys:     []string{"space", "enter", "t"},
			Label:    "Toggle",
			Disabled: isTipsOnProject,
			OnPress:  toggleRow,
		},
		uicomponents.KeyAction{
			Keys:     []string{"e", "E"},
			Label:    "Edit",
			Disabled: selected.id == generalTips,
			OnPress:  openEdit,
		},
		uicomponents.KeyAction{
			Keys:     []string{"r", "x", "backspace", "delete"},
			Hint:     "r/x",
			Label:    "Reset",
			Disabled: isTipsOnProject,
			OnPress:  resetRow,
		},
	)

	uicomponents.UseTabChrome(uicomponents.TabChrome{
		Actions:          actions,
		Error:            localError(),
		LockKeys:         inInput(),
		OverrideBindings: []uicomponents.KeyBinding{{Key: "enter", Label: "Save"}, {Key: "esc", Label: "Cancel"}},
	})

	var prompt kx.Node
	if inInput() {
		prompt = SettingsInlineInput.Props(SettingsInlineInputProps{
			Title:       fmt.Sprintf("Edit %s (%s):", selected.label, props.Title),
			Hint:        "Leave blank and press Enter to disable in this scope.",
			Placeholder: defaultAttributionForID(selected.id, props.Response.Defaults),
			InputRef:    inputRef,
			Value:       inputText(),
			Sheet:       sheet,
			OnChange: func(val string) {
				setInputText(val)

				if localError() != "" {
					setLocalError("")
				}
			},
			OnSubmit: func() {
				trimmed := strings.TrimSpace(inputText())
				if strings.ContainsAny(trimmed, "\n\r") {
					setLocalError("Value must be a single line")
					return
				}

				var patch api.AttributionPatch
				if selected.id == generalCommit {
					patch.Commit = api.PatchSet(trimmed)
				} else {
					patch.PR = api.PatchSet(trimmed)
				}

				submitPatch(api.UpdateSettingsRequest{
					Scope:       props.Scope,
					Attribution: &patch,
				})
				setInInput(false)
				setInputText("")
			},
			OnCancel: func() {
				clearError()
				setInInput(false)
				setInputText("")
			},
		})
	}

	return kx.Fragment(
		SettingsGeneralTab.Props(SettingsGeneralTabProps{
			Scope:     props.Scope,
			Title:     props.Title,
			ScopePath: props.ScopePath,
			Doc:       props.Doc,
			Response:  props.Response,
			Rows:      rows,
			Cursor:    cur,
			Row:       props.Row,
		}),
		prompt,
	)
})

// SettingsGeneralTabProps defines props for SettingsGeneralTab.
type SettingsGeneralTabProps struct {
	Scope     api.PermissionScope
	Title     string
	ScopePath string
	Doc       api.Settings
	Response  api.SettingsResponse
	Rows      []settingsGeneralRow
	Cursor    int
	Row       func(style.Style, string) kx.Node
}

// SettingsGeneralTab renders the General preferences table and detail footer.
var SettingsGeneralTab = kx.FC("SettingsGeneralTab", func(p SettingsGeneralTabProps) kx.Node {
	palette := styles.Use(NewSettingsConfigEditorStyles)
	sheet := palette.EditorStyles
	selectedRow := p.Rows[p.Cursor]

	wrapColumn := func(text string, indent int) kx.Node {
		return term.Box.Style(
			palette.Column.PaddingLeft(indent),
			term.Span.Style(palette.Wrap, kx.Text(text)),
		)
	}

	var valuePreview string

	switch selectedRow.id {
	case generalCommit:
		eff := effectiveCommitValue(p.Response.Effective)
		if eff == "" {
			valuePreview = "effective: (disabled)"
		} else {
			valuePreview = "effective: " + eff
		}
	case generalPR:
		eff := effectivePRValue(p.Response.Effective)
		if eff == "" {
			valuePreview = "effective: (disabled)"
		} else {
			valuePreview = "effective: " + eff
		}
	case generalTips:
		if p.Response.Effective.CLI.TipsEnabled() {
			valuePreview = "effective: enabled"
		} else {
			valuePreview = "effective: disabled"
		}
	}

	keyFooter := "key: " + selectedRow.key
	if selectedRow.id == generalTips && p.Scope != api.ScopeGlobal {
		keyFooter += " · global-only (press s to switch to Global)"
	}

	return kx.Fragment(
		kx.If(p.ScopePath != "", func() kx.Node {
			return p.Row(sheet.Muted, "File: "+format.ShortenHomePath(p.ScopePath))
		}),
		p.Row(sheet.Muted, ""),
		p.Row(sheet.Muted, settingsRowText("Setting", "Effective", p.Title+" override")),
		kx.Map(p.Rows, func(r settingsGeneralRow, i int) kx.Node {
			selected := p.Cursor == i

			rowStyle := sheet.Secondary
			if selected {
				rowStyle = sheet.Primary
			}

			mark := "  "
			if selected {
				mark = "❯ "
			}

			effCell, overCell := generalRowCells(r.id, p.Scope, p.Doc, p.Response)

			return p.Row(rowStyle, mark+settingsRowText(r.label, effCell, overCell))
		}),
		p.Row(sheet.Muted, ""),
		wrapColumn(selectedRow.desc, 2),
		wrapColumn(valuePreview, 2),
		p.Row(sheet.Muted, "  "+keyFooter),
	)
})

// SettingsPromptsPage coordinates dynamic built-in prompt feature toggles.
var SettingsPromptsPage = kx.FC("SettingsPromptsPage", func(props SettingsPageProps) kx.Node {
	features := props.Response.Defaults.PromptFeatures
	cursor := uicomponents.UseCursor(len(features), 0)
	cur := cursor.Index

	clearError := func() {
		if props.OnClearError != nil {
			props.OnClearError()
		}
	}

	toggleFeature := func() {
		if len(features) == 0 || props.OnPatch == nil {
			return
		}

		clearError()
		feat := features[cur]
		eff := effectiveFeatureEnabled(props.Response.Effective, feat)
		next := !eff

		props.OnPatch(api.UpdateSettingsRequest{
			Scope: props.Scope,
			Prompts: &api.PromptsPatch{
				Features: map[string]*bool{feat.Name: &next},
			},
		})
	}

	resetFeature := func() {
		if len(features) == 0 || props.OnPatch == nil {
			return
		}

		clearError()
		feat := features[cur]

		props.OnPatch(api.UpdateSettingsRequest{
			Scope: props.Scope,
			Prompts: &api.PromptsPatch{
				Features: map[string]*bool{feat.Name: nil},
			},
		})
	}

	actions := props.actions(cursor)
	actions = append(actions,
		uicomponents.KeyAction{
			Keys:     []string{"space", "enter", "t"},
			Label:    "Toggle",
			Disabled: len(features) == 0,
			OnPress:  toggleFeature,
		},
		uicomponents.KeyAction{
			Keys:     []string{"r", "x", "backspace", "delete"},
			Hint:     "r/x",
			Label:    "Reset",
			Disabled: len(features) == 0,
			OnPress:  resetFeature,
		},
	)

	uicomponents.UseTabChrome(uicomponents.TabChrome{Actions: actions})

	return SettingsPromptsTab.Props(SettingsPromptsTabProps{
		Title:     props.Title,
		ScopePath: props.ScopePath,
		Doc:       props.Doc,
		Response:  props.Response,
		Cursor:    cur,
		Row:       props.Row,
	})
})

// SettingsPromptsTabProps defines props for SettingsPromptsTab.
type SettingsPromptsTabProps struct {
	Title     string
	ScopePath string
	Doc       api.Settings
	Response  api.SettingsResponse
	Cursor    int
	Row       func(style.Style, string) kx.Node
}

// SettingsPromptsTab renders the built-in prompt feature toggles table.
var SettingsPromptsTab = kx.FC("SettingsPromptsTab", func(p SettingsPromptsTabProps) kx.Node {
	palette := styles.Use(NewSettingsConfigEditorStyles)
	sheet := palette.EditorStyles
	features := p.Response.Defaults.PromptFeatures

	wrapColumn := func(text string, indent int) kx.Node {
		return term.Box.Style(
			palette.Column.PaddingLeft(indent),
			term.Span.Style(palette.Wrap, kx.Text(text)),
		)
	}

	if len(features) == 0 {
		return kx.Fragment(
			kx.If(p.ScopePath != "", func() kx.Node {
				return p.Row(sheet.Muted, "File: "+format.ShortenHomePath(p.ScopePath))
			}),
			p.Row(sheet.Secondary, "No configurable prompt features available."),
		)
	}

	selectedFeat := features[p.Cursor]
	defState := "off"

	if selectedFeat.DefaultEnabled {
		defState = "on"
	}

	return kx.Fragment(
		kx.If(p.ScopePath != "", func() kx.Node {
			return p.Row(sheet.Muted, "File: "+format.ShortenHomePath(p.ScopePath))
		}),
		p.Row(sheet.Muted, ""),
		p.Row(sheet.Muted, settingsRowText("Feature", "Effective", p.Title+" override")),
		kx.Map(features, func(feat api.PromptFeatureInfo, i int) kx.Node {
			selected := p.Cursor == i

			rowStyle := sheet.Secondary
			if selected {
				rowStyle = sheet.Primary
			}

			mark := "  "
			if selected {
				mark = "❯ "
			}

			effCell := "○ off"
			if effectiveFeatureEnabled(p.Response.Effective, feat) {
				effCell = "● on"
			}

			overCell := "inherited"

			if p.Doc.Prompts != nil {
				if val, ok := p.Doc.Prompts.Features[feat.Name]; ok {
					overCell = fmt.Sprintf("%v", val)
				}
			}

			return p.Row(rowStyle, mark+settingsRowText(feat.Name, effCell, overCell))
		}),
		p.Row(sheet.Muted, ""),
		wrapColumn(selectedFeat.Description, 2),
		p.Row(sheet.Muted, fmt.Sprintf("  key: prompts.features.%s · default: %s", selectedFeat.Name, defState)),
	)
})

// SettingsInstructionsPage coordinates adding, editing, deleting, and resetting prompts.append entries.
var SettingsInstructionsPage = kx.FC("SettingsInstructionsPage", func(props SettingsPageProps) kx.Node {
	sheet := styles.Use(NewSettingsConfigEditorStyles)
	lines := scopeAppendLines(props.Doc)
	inherited := scopeAppendLines(props.Response.Global)

	inInput, setInInput := kx.UseState(false)
	editIndex, setEditIndex := kx.UseState(-1)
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

	cursor := uicomponents.UseCursor(len(lines), 0)
	cur := cursor.Index

	openInput := func(idx int, initial string) {
		setEditIndex(idx)
		setInputText(initial)
		setInInput(true)
		clearError()
	}

	submitAppend := func(next []string) {
		if props.OnPatch == nil {
			return
		}

		patch := api.PatchReset[[]string]()
		if len(next) > 0 {
			patch = api.PatchSet(next)
		}

		props.OnPatch(api.UpdateSettingsRequest{
			Scope:   props.Scope,
			Prompts: &api.PromptsPatch{Append: patch},
		})
	}

	actions := props.actions(cursor)
	actions = append(actions,
		uicomponents.KeyAction{
			Keys:    []string{"a", "A"},
			Label:   "Add",
			OnPress: func() { openInput(-1, "") },
		},
		uicomponents.KeyAction{
			Keys:     []string{"e", "E"},
			Label:    "Edit",
			Disabled: len(lines) == 0,
			OnPress:  func() { openInput(cur, lines[cur]) },
		},
		uicomponents.KeyAction{
			Keys:     []string{"d", "D", "backspace", "delete"},
			Hint:     "d/⌫",
			Label:    "Delete",
			Disabled: len(lines) == 0,
			OnPress: func() {
				clearError()
				next := make([]string, 0, len(lines)-1)
				next = append(next, lines[:cur]...)
				next = append(next, lines[cur+1:]...)
				submitAppend(next)
			},
		},
		uicomponents.KeyAction{
			Keys:     []string{"r", "x"},
			Hint:     "r/x",
			Label:    "Reset",
			Disabled: len(lines) == 0,
			OnPress: func() {
				clearError()

				if props.OnPatch != nil {
					props.OnPatch(api.UpdateSettingsRequest{
						Scope:   props.Scope,
						Prompts: &api.PromptsPatch{Append: api.PatchReset[[]string]()},
					})
				}
			},
		},
	)

	uicomponents.UseTabChrome(uicomponents.TabChrome{
		Actions:          actions,
		Error:            localError(),
		LockKeys:         inInput(),
		OverrideBindings: []uicomponents.KeyBinding{{Key: "enter", Label: "Save"}, {Key: "esc", Label: "Cancel"}},
	})

	listHeight := max(props.Height-12, 5)
	start, end := windowIndex(cur, len(lines), listHeight)

	var prompt kx.Node

	if inInput() {
		inputTitle := fmt.Sprintf("Add instruction (%s):", props.Title)
		if editIndex() >= 0 {
			inputTitle = fmt.Sprintf("Edit instruction (%s):", props.Title)
		}

		prompt = SettingsInlineInput.Props(SettingsInlineInputProps{
			Title:       inputTitle,
			Hint:        "Example: Keep responses concise and prefer standard library helpers.",
			Placeholder: "Enter instruction...",
			InputRef:    inputRef,
			Value:       inputText(),
			Sheet:       sheet,
			OnChange: func(val string) {
				setInputText(val)

				if localError() != "" {
					setLocalError("")
				}
			},
			OnSubmit: func() {
				trimmed := strings.TrimSpace(inputText())
				if trimmed == "" {
					setLocalError("Instruction must not be empty")
					return
				}

				if strings.ContainsAny(trimmed, "\n\r") {
					setLocalError("Instruction must be a single line")
					return
				}

				next := slices.Clone(lines)
				if idx := editIndex(); idx >= 0 && idx < len(next) {
					next[idx] = trimmed
				} else {
					next = append(next, trimmed)
				}

				submitAppend(next)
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
	}

	return kx.Fragment(
		SettingsInstructionsTab.Props(SettingsInstructionsTabProps{
			Title:       props.Title,
			ScopePath:   props.ScopePath,
			Lines:       lines,
			Inherited:   inherited,
			ShowInherit: props.Scope == api.ScopeProject && len(inherited) > 0,
			Cursor:      cur,
			Start:       start,
			End:         end,
			Row:         props.Row,
		}),
		prompt,
	)
})

// SettingsInstructionsTabProps defines props for SettingsInstructionsTab.
type SettingsInstructionsTabProps struct {
	Title       string
	ScopePath   string
	Lines       []string
	Inherited   []string
	ShowInherit bool
	Cursor      int
	Start       int
	End         int
	Row         func(style.Style, string) kx.Node
}

// SettingsInstructionsTab renders the appended instructions list for the active scope.
var SettingsInstructionsTab = kx.FC("SettingsInstructionsTab", func(p SettingsInstructionsTabProps) kx.Node {
	sheet := styles.Use(NewSettingsConfigEditorStyles).EditorStyles

	return kx.Fragment(
		kx.If(p.ScopePath != "", func() kx.Node {
			return p.Row(sheet.Muted, "File: "+format.ShortenHomePath(p.ScopePath))
		}),
		p.Row(sheet.Secondary, fmt.Sprintf("Appended instructions — %s (%d)", p.Title, len(p.Lines))),
		kx.If(len(p.Lines) == 0, func() kx.Node {
			return p.Row(sheet.Secondary, "No instructions configured in this scope. Press a to add one.")
		}),
		kx.If(p.Start > 0, func() kx.Node {
			return p.Row(sheet.Muted, fmt.Sprintf("  ↑ %d more", p.Start))
		}),
		kx.Map(p.Lines[p.Start:p.End], func(line string, i int) kx.Node {
			if p.Start+i == p.Cursor {
				return p.Row(sheet.Primary, "❯ "+line)
			}

			return p.Row(sheet.Secondary, "  "+line)
		}),
		kx.If(p.End < len(p.Lines), func() kx.Node {
			return p.Row(sheet.Muted, fmt.Sprintf("  ↓ %d more", len(p.Lines)-p.End))
		}),
		kx.If(p.ShowInherit, func() kx.Node {
			return kx.Fragment(
				p.Row(sheet.Muted, ""),
				p.Row(
					sheet.Muted,
					fmt.Sprintf("Inherited from Global (%d) — press s to edit Global", len(p.Inherited)),
				),
				kx.Map(p.Inherited, func(line string, _ int) kx.Node {
					return p.Row(sheet.Muted, "  "+line)
				}),
			)
		}),
	)
})

// SettingsEffectivePage renders the read-only scrollable merged effective settings view.
var SettingsEffectivePage = kx.FC("SettingsEffectivePage", func(props SettingsPageProps) kx.Node {
	offset, setOffset := kx.UseState(0)
	resolvedContent := resolvedSettingsLines(props.Response)

	const reserved = 7

	viewport := 22
	if props.Height > 0 {
		viewport = max(props.Height-reserved, 4)
	}

	maxOffset := max(0, len(resolvedContent)-viewport)
	pos := min(offset(), maxOffset)
	move := func(delta int) { setOffset(max(0, min(maxOffset, pos+delta))) }

	actions := sandboxMoveActions(move, "Scroll")
	actions = append(actions,
		uicomponents.KeyAction{
			Keys:    []string{"pgup"},
			Hint:    "pgup/pgdn",
			Label:   "Page",
			OnPress: func() { move(-viewport) },
		},
		uicomponents.KeyAction{Keys: []string{"pgdown", "space"}, OnPress: func() { move(viewport) }},
		uicomponents.KeyAction{Keys: []string{"g"}, OnPress: func() { setOffset(0) }},
		uicomponents.KeyAction{Keys: []string{"G", "shift+g"}, OnPress: func() { setOffset(maxOffset) }},
	)
	uicomponents.UseTabChrome(uicomponents.TabChrome{Actions: actions})

	return SandboxResolvedTab.Props(SandboxResolvedTabProps{
		Lines:        resolvedContent,
		Pos:          pos,
		End:          min(len(resolvedContent), pos+viewport),
		Total:        len(resolvedContent),
		ContentWidth: props.Width,
		Row:          props.Row,
	})
})

// SettingsInlineInputProps defines props for SettingsInlineInput.
type SettingsInlineInputProps struct {
	Title       string
	Hint        string
	Placeholder string
	InputRef    kx.Ref[dom.Element]
	Value       string
	Sheet       SettingsConfigEditorStyles
	OnChange    func(string)
	OnSubmit    func()
	OnCancel    func()
}

// SettingsInlineInput renders a guarded single-line prompt input inside a settings tab.
var SettingsInlineInput = kx.FC("SettingsInlineInput", func(p SettingsInlineInputProps) kx.Node {
	return kx.Fragment(
		term.Box(term.BoxProps{}, term.Span.Style(p.Sheet.Primary, kx.Text(p.Title))),
		term.Box.Style(
			p.Sheet.InputRow,
			term.Span.Style(p.Sheet.Primary, kx.Text("❯ ")),
			term.Input(term.InputProps{
				Ref:         p.InputRef,
				Value:       p.Value,
				Placeholder: p.Placeholder,
				Style:       p.Sheet.Input,
				OnValueChange: func(val string) {
					if p.OnChange != nil {
						p.OnChange(val)
					}
				},
				OnKeyDown: func(ke *event.KeyEvent) {
					switch {
					case ke.MatchString("enter"):
						ke.PreventDefault()
						ke.StopPropagation()

						if p.OnSubmit != nil {
							p.OnSubmit()
						}
					case ke.MatchString("esc", "escape"):
						ke.PreventDefault()
						ke.StopPropagation()

						if p.OnCancel != nil {
							p.OnCancel()
						}
					}
				},
			}),
		),
		kx.If(p.Hint != "", func() kx.Node {
			return term.Box(term.BoxProps{}, term.Span.Style(p.Sheet.EditorStyles.Muted, kx.Text(p.Hint)))
		}),
	)
})

func (p SettingsPageProps) actions(cursor uicomponents.Cursor) []uicomponents.KeyAction {
	return append(
		[]uicomponents.KeyAction{
			{Keys: []string{"s"}, Label: "Scope", OnPress: func() { cursor.Set(0); p.ChangeScope() }},
		},
		sandboxMoveActions(cursor.Move, "Move")...,
	)
}

type settingsEditorTab int

const (
	settingsTabGeneral settingsEditorTab = iota
	settingsTabPrompts
	settingsTabInstructions
	settingsTabEffective
)

type settingsGeneralID int

const (
	generalCommit settingsGeneralID = iota
	generalPR
	generalTips
)

type settingsGeneralRow struct {
	id    settingsGeneralID
	label string
	key   string
	desc  string
}

func settingsGeneralRows() []settingsGeneralRow {
	return []settingsGeneralRow{
		{
			id:    generalCommit,
			label: "Commit attribution",
			key:   "attribution.commit",
			desc:  "Git commit trailer appended by bash tool commit guidance.",
		},
		{
			id:    generalPR,
			label: "PR attribution",
			key:   "attribution.pr",
			desc:  "Footer appended to pull request bodies created via gh pr create.",
		},
		{
			id:    generalTips,
			label: "Interactive CLI tips",
			key:   "cli.tips",
			desc:  "Show workflow hints and idle /compact or /clear nudges above the composer.",
		},
	}
}

func settingsTabMeta(active settingsEditorTab, scopeTitle string, saving bool) string {
	var parts []string

	if active != settingsTabEffective {
		projectLabel := "Project"
		globalLabel := "[Global]"

		if scopeTitle == "Project" {
			projectLabel = "[Project]"
			globalLabel = "Global"
		}

		parts = append(parts, "scope: "+projectLabel+" · "+globalLabel)
	}

	if saving {
		parts = append(parts, "saving…")
	}

	return strings.Join(parts, "  · ")
}

func settingsRowText(label, effective, override string) string {
	return fmt.Sprintf("%-*s%-14s%s", policyLabelCol, label, effective, override)
}

func scopeCommitValue(doc api.Settings) *string {
	if doc.Attribution == nil {
		return nil
	}

	return doc.Attribution.Commit
}

func scopePRValue(doc api.Settings) *string {
	if doc.Attribution == nil {
		return nil
	}

	return doc.Attribution.PR
}

func effectiveCommitValue(eff api.Settings) string {
	if eff.Attribution == nil || eff.Attribution.Commit == nil {
		return ""
	}

	return *eff.Attribution.Commit
}

func effectivePRValue(eff api.Settings) string {
	if eff.Attribution == nil || eff.Attribution.PR == nil {
		return ""
	}

	return *eff.Attribution.PR
}

func defaultAttributionForID(id settingsGeneralID, defs api.SettingsDefaults) string {
	if id == generalCommit {
		return defs.CommitAttribution
	}

	return defs.PRAttribution
}

func toggleAttributionValue(scopeVal *string, effVal, defVal string) string {
	if scopeVal != nil {
		if strings.TrimSpace(*scopeVal) != "" {
			return ""
		}

		return defVal
	}

	if strings.TrimSpace(effVal) != "" {
		return ""
	}

	return defVal
}

func initialAttributionEdit(id settingsGeneralID, doc api.Settings, resp api.SettingsResponse) string {
	if id == generalCommit {
		if v := scopeCommitValue(doc); v != nil {
			return *v
		}

		if eff := effectiveCommitValue(resp.Effective); eff != "" {
			return eff
		}

		return resp.Defaults.CommitAttribution
	}

	if v := scopePRValue(doc); v != nil {
		return *v
	}

	if eff := effectivePRValue(resp.Effective); eff != "" {
		return eff
	}

	return resp.Defaults.PRAttribution
}

func generalRowCells(
	id settingsGeneralID,
	scope api.PermissionScope,
	doc api.Settings,
	resp api.SettingsResponse,
) (string, string) {
	switch id {
	case generalCommit:
		return formatAttributionCells(
			effectiveCommitValue(resp.Effective),
			scopeCommitValue(doc),
			resp.Defaults.CommitAttribution,
		)
	case generalPR:
		return formatAttributionCells(
			effectivePRValue(resp.Effective),
			scopePRValue(doc),
			resp.Defaults.PRAttribution,
		)
	case generalTips:
		effCell := "○ off"
		if resp.Effective.CLI.TipsEnabled() {
			effCell = "● on"
		}

		if scope != api.ScopeGlobal {
			return effCell, "global-only (press s)"
		}

		overCell := "default (on)"
		if resp.Global.CLI != nil && resp.Global.CLI.Tips != nil {
			overCell = fmt.Sprintf("%v", *resp.Global.CLI.Tips)
		}

		return effCell, overCell
	default:
		return "", ""
	}
}

func formatAttributionCells(eff string, scopeVal *string, def string) (string, string) {
	effCell := "○ disabled"

	if eff != "" {
		if eff == def {
			effCell = "● default"
		} else {
			effCell = "● custom"
		}
	}

	overCell := "inherited"

	if scopeVal != nil {
		switch *scopeVal {
		case "":
			overCell = "disabled"
		case def:
			overCell = "default"
		default:
			overCell = "custom"
		}
	}

	return effCell, overCell
}

func effectiveFeatureEnabled(eff api.Settings, feat api.PromptFeatureInfo) bool {
	if eff.Prompts == nil || eff.Prompts.Features == nil {
		return feat.DefaultEnabled
	}

	val, ok := eff.Prompts.Features[feat.Name]
	if !ok {
		return feat.DefaultEnabled
	}

	return val
}

func scopeAppendLines(doc api.Settings) []string {
	if doc.Prompts == nil {
		return nil
	}

	return doc.Prompts.Append
}

func resolvedSettingsLines(resp api.SettingsResponse) []sandboxLine {
	lines := []sandboxLine{
		{spans: []sandboxSpan{{text: "Attribution", role: lineHeading}}},
	}

	commit := effectiveCommitValue(resp.Effective)
	if commit == "" {
		lines = append(lines, resolvedKVLine("Commit:", "disabled", lineMuted))
	} else {
		lines = append(lines, resolvedKVLine("Commit:", commit, lineSuccess))
	}

	pr := effectivePRValue(resp.Effective)
	if pr == "" {
		lines = append(lines, resolvedKVLine("PR:", "disabled", lineMuted))
	} else {
		lines = append(lines, resolvedKVLine("PR:", pr, lineSuccess))
	}

	lines = append(lines,
		sandboxLine{},
		sandboxLine{spans: []sandboxSpan{{text: "CLI", role: lineHeading}}},
	)

	if resp.Effective.CLI.TipsEnabled() {
		lines = append(lines, resolvedKVLine("Interactive tips:", "on", lineSuccess))
	} else {
		lines = append(lines, resolvedKVLine("Interactive tips:", "off", lineMuted))
	}

	lines = append(lines,
		sandboxLine{},
		sandboxLine{spans: []sandboxSpan{{text: "Prompt features", role: lineHeading}}},
	)

	if len(resp.Defaults.PromptFeatures) == 0 {
		lines = append(lines, resolvedKVLine("Features:", "none", lineMuted))
	} else {
		for _, feat := range resp.Defaults.PromptFeatures {
			if effectiveFeatureEnabled(resp.Effective, feat) {
				lines = append(lines, resolvedKVLine(feat.Name+":", "on", lineSuccess))
			} else {
				lines = append(lines, resolvedKVLine(feat.Name+":", "off", lineMuted))
			}
		}
	}

	lines = append(lines,
		sandboxLine{},
		sandboxLine{spans: []sandboxSpan{{text: "Appended instructions", role: lineHeading}}},
	)

	effAppend := scopeAppendLines(resp.Effective)
	if len(effAppend) == 0 {
		lines = append(lines, resolvedKVLine("Instructions:", "none", lineMuted))
	} else {
		lines = append(lines, resolvedKVLine(
			"Instructions:",
			fmt.Sprintf("%d (global then project)", len(effAppend)),
			lineAccent,
		))

		for _, line := range effAppend {
			lines = append(lines, sandboxLine{spans: []sandboxSpan{
				{text: "  - " + line, role: linePrimaryText},
			}})
		}
	}

	lines = append(lines,
		sandboxLine{},
		sandboxLine{spans: []sandboxSpan{{text: "Files", role: lineHeading}}},
		resolvedKVLine("Global:", format.ShortenHomePath(resp.Paths.Global), lineAccent),
		resolvedKVLine("Project:", format.ShortenHomePath(resp.Paths.Project), lineAccent),
	)

	return lines
}
