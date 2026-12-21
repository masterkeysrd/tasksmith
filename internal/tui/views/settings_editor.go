package components

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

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
	resolvedIconMode := icon.UseMode()

	scopeDoc := func(scope api.PermissionScope) (api.Settings, string) {
		if scope == api.ScopeGlobal {
			return props.Response.Global, props.Response.Paths.Global
		}

		return props.Response.Project, props.Response.Paths.Project
	}

	makePage := func(ctx ScopedEditorContext) settingsPageData {
		doc, scopePath := scopeDoc(ctx.Scope)

		return settingsPageData{
			SettingsConfigEditorProps: props,
			Ctx:                       ctx,
			Doc:                       doc,
			ScopePath:                 scopePath,
			ResolvedIconMode:          resolvedIconMode,
		}
	}

	return ScopedEditorShell.Props(ScopedEditorShellProps{
		Title:        "Settings",
		Saving:       props.Saving,
		ErrorMessage: props.ErrorMessage,
		OnClearError: props.OnClearError,
		OnClose:      props.OnClose,
		Tabs: []ScopedTab{
			{
				Label:   "General",
				Content: func(ctx ScopedEditorContext) kx.Node { return SettingsGeneralPage.Props(makePage(ctx)) },
			},
			{
				Label:   "Prompts",
				Content: func(ctx ScopedEditorContext) kx.Node { return SettingsPromptsPage.Props(makePage(ctx)) },
			},
			{
				LabelFunc: func(ctx ScopedEditorContext) string {
					doc, _ := scopeDoc(ctx.Scope)

					return fmt.Sprintf("Instructions (%d)", len(scopeAppendLines(doc)))
				},
				Content: func(ctx ScopedEditorContext) kx.Node {
					return SettingsInstructionsPage.Props(makePage(ctx))
				},
			},
			{
				Label:     "Effective",
				HideScope: true,
				Content: func(ctx ScopedEditorContext) kx.Node {
					return uicomponents.SectionedKV.Props(uicomponents.SectionedKVProps{
						Sections:      resolvedSettingsSections(props.Response, resolvedIconMode),
						MinLabelWidth: 22,
						Width:         ctx.Width,
					})
				},
			},
		},
	})
})

type settingsPageData struct {
	SettingsConfigEditorProps
	Ctx              ScopedEditorContext
	Doc              api.Settings
	ScopePath        string
	ResolvedIconMode icon.Mode
}

// SettingsGeneralPage coordinates attribution and global CLI tip preferences.
var SettingsGeneralPage = kx.FC("SettingsGeneralPage", func(p settingsPageData) kx.Node {
	submitPatch := func(req api.UpdateSettingsRequest) {
		if p.OnPatch != nil {
			p.OnPatch(req)
		}
	}

	commitItem := buildAttributionItem(
		"commit",
		"Commit attribution",
		"attribution.commit",
		"Git commit trailer appended by bash tool commit guidance.",
		scopeCommitValue(p.Doc),
		effectiveCommitValue(p.Response.Effective),
		p.Response.Defaults.CommitAttribution,
		p.Ctx,
		func(patch api.PatchValue[string]) {
			submitPatch(api.UpdateSettingsRequest{
				Scope:       p.Ctx.Scope,
				Attribution: &api.AttributionPatch{Commit: patch},
			})
		},
	)

	prItem := buildAttributionItem(
		"pr",
		"PR attribution",
		"attribution.pr",
		"Footer appended to pull request bodies created via gh pr create.",
		scopePRValue(p.Doc),
		effectivePRValue(p.Response.Effective),
		p.Response.Defaults.PRAttribution,
		p.Ctx,
		func(patch api.PatchValue[string]) {
			submitPatch(api.UpdateSettingsRequest{
				Scope:       p.Ctx.Scope,
				Attribution: &api.AttributionPatch{PR: patch},
			})
		},
	)

	tipsItem := buildTipsItem(p.Response, p.Ctx.Scope, submitPatch)
	copyOnSelectItem := buildCopyOnSelectItem(p.Response, p.Ctx.Scope, submitPatch)
	iconsItem := buildIconsItem(p.Response, p.Ctx.Scope, p.ResolvedIconMode, submitPatch)
	bellItem := buildBellItem(p.Response, p.Ctx.Scope, submitPatch)
	shellItem := buildShellItem(p.Doc, p.Response, p.Ctx, submitPatch)

	return renderWithScopeHeader(
		p.ScopePath,
		p.Ctx.Width,
		true,
		uicomponents.SettingList.Props(uicomponents.SettingListProps{
			HeaderLabel:     "Setting",
			HeaderEffective: "Effective",
			HeaderOverride:  p.Ctx.ScopeTitle + " override",
			Items: []uicomponents.SettingItem{
				commitItem,
				prItem,
				tipsItem,
				copyOnSelectItem,
				iconsItem,
				bellItem,
				shellItem,
			},
			Width:         p.Ctx.Width,
			OnSwitchScope: p.Ctx.SwitchScope,
			OnClearError:  p.OnClearError,
		}),
	)
})

// SettingsPromptsPage coordinates dynamic built-in prompt feature toggles.
var SettingsPromptsPage = kx.FC("SettingsPromptsPage", func(p settingsPageData) kx.Node {
	features := p.Response.Defaults.PromptFeatures
	items := make([]uicomponents.SettingItem, len(features))

	for i, feat := range features {
		f := feat
		eff := effectiveFeatureEnabled(p.Response.Effective, f)

		effCell, effTone := "○ off", uicomponents.ToneMuted
		if eff {
			effCell, effTone = "● on", uicomponents.ToneSuccess
		}

		overCell := "inherited"

		if p.Doc.Prompts != nil {
			if val, ok := p.Doc.Prompts.Features[f.Name]; ok {
				overCell = fmt.Sprintf("%v", val)
			}
		}

		defState := "off"
		if f.DefaultEnabled {
			defState = "on"
		}

		items[i] = uicomponents.SettingItem{
			ID:            f.Name,
			Label:         f.Name,
			Description:   f.Description,
			Key:           "prompts.features." + f.Name,
			KeyNote:       "default: " + defState,
			Effective:     effCell,
			EffectiveTone: effTone,
			Override:      overCell,
			OnToggle: func() {
				if p.OnPatch == nil {
					return
				}

				next := !eff
				p.OnPatch(api.UpdateSettingsRequest{
					Scope:   p.Ctx.Scope,
					Prompts: &api.PromptsPatch{Features: map[string]*bool{f.Name: &next}},
				})
			},
			OnReset: func() {
				if p.OnPatch == nil {
					return
				}

				p.OnPatch(api.UpdateSettingsRequest{
					Scope:   p.Ctx.Scope,
					Prompts: &api.PromptsPatch{Features: map[string]*bool{f.Name: nil}},
				})
			},
		}
	}

	return renderWithScopeHeader(
		p.ScopePath,
		p.Ctx.Width,
		len(items) > 0,
		uicomponents.SettingList.Props(uicomponents.SettingListProps{
			HeaderLabel:     "Feature",
			HeaderEffective: "Effective",
			HeaderOverride:  p.Ctx.ScopeTitle + " override",
			Items:           items,
			EmptyText:       "No configurable prompt features available.",
			Width:           p.Ctx.Width,
			OnSwitchScope:   p.Ctx.SwitchScope,
			OnClearError:    p.OnClearError,
		}),
	)
})

// SettingsInstructionsPage coordinates adding, editing, deleting, and resetting prompts.append entries.
var SettingsInstructionsPage = kx.FC("SettingsInstructionsPage", func(p settingsPageData) kx.Node {
	lines := scopeAppendLines(p.Doc)
	inherited := scopeAppendLines(p.Response.Global)

	var shownInherited []string
	if p.Ctx.Scope == api.ScopeProject && len(inherited) > 0 {
		shownInherited = inherited
	}

	submitAppend := func(next []string) {
		if p.OnPatch == nil {
			return
		}

		patch := api.PatchReset[[]string]()
		if len(next) > 0 {
			patch = api.PatchSet(next)
		}

		p.OnPatch(api.UpdateSettingsRequest{
			Scope:   p.Ctx.Scope,
			Prompts: &api.PromptsPatch{Append: patch},
		})
	}

	return renderWithScopeHeader(
		p.ScopePath,
		p.Ctx.Width,
		false,
		uicomponents.EditableList.Props(uicomponents.EditableListProps{
			Header:          fmt.Sprintf("Appended instructions — %s (%d)", p.Ctx.ScopeTitle, len(lines)),
			Items:           lines,
			EmptyText:       "No instructions configured in this scope. Press a to add one.",
			InheritedHeader: fmt.Sprintf("Inherited from Global (%d) — press s to edit Global", len(inherited)),
			Inherited:       shownInherited,
			Width:           p.Ctx.Width,
			AddLabel:        fmt.Sprintf("Add instruction (%s):", p.Ctx.ScopeTitle),
			EditLabel:       fmt.Sprintf("Edit instruction (%s):", p.Ctx.ScopeTitle),
			Placeholder:     "Enter instruction...",
			Helper:          "Example: Keep responses concise and prefer standard library helpers.",
			Validate:        validateSingleLine("Instruction"),
			OnAdd: func(val string) {
				next := append(slices.Clone(lines), strings.TrimSpace(val))
				submitAppend(next)
			},
			OnEdit: func(idx int, val string) {
				next := slices.Clone(lines)
				next[idx] = strings.TrimSpace(val)
				submitAppend(next)
			},
			OnDelete: func(idx int) {
				next := make([]string, 0, len(lines)-1)
				next = append(next, lines[:idx]...)
				next = append(next, lines[idx+1:]...)
				submitAppend(next)
			},
			OnReset:       func() { submitAppend(nil) },
			OnSwitchScope: p.Ctx.SwitchScope,
			OnClearError:  p.OnClearError,
		}),
	)
})

func renderWithScopeHeader(scopePath string, width int, gapAfter bool, body kx.Node) kx.Node {
	header := ScopedFileHeader(scopePath, width)
	if header == nil {
		return body
	}

	if gapAfter {
		body = ui.Box.Style(style.S().MarginTop(1), body)
	}

	return kx.Fragment(header, body)
}

func buildAttributionItem(
	id, label, key, desc string,
	scopeVal *string,
	effVal, defVal string,
	ctx ScopedEditorContext,
	send func(api.PatchValue[string]),
) uicomponents.SettingItem {
	effCell, overCell := formatAttributionCells(effVal, scopeVal, defVal)

	effTone := uicomponents.ToneMuted
	preview := "effective: (disabled)"

	if effVal != "" {
		effTone = uicomponents.ToneSuccess
		preview = "effective: " + effVal
	}

	initial := defVal
	if scopeVal != nil {
		initial = *scopeVal
	} else if effVal != "" {
		initial = effVal
	}

	return uicomponents.SettingItem{
		ID:            id,
		Label:         label,
		Description:   desc,
		Key:           key,
		Effective:     effCell,
		EffectiveTone: effTone,
		Override:      overCell,
		Preview:       preview,
		CanEdit:       true,
		EditTitle:     fmt.Sprintf("Edit %s (%s):", label, ctx.ScopeTitle),
		InitialValue:  initial,
		Placeholder:   defVal,
		EditHelper:    "Leave blank and press Enter to disable in this scope.",
		Validate: func(val string) string {
			if strings.ContainsAny(strings.TrimSpace(val), "\n\r") {
				return "Value must be a single line"
			}

			return ""
		},
		OnToggle: func() {
			next := toggleAttributionValue(scopeVal, effVal, defVal)
			send(api.PatchSet(next))
		},
		OnEdit: func(val string) {
			send(api.PatchSet(strings.TrimSpace(val)))
		},
		OnReset: func() {
			send(api.PatchReset[string]())
		},
	}
}

func buildTipsItem(
	resp api.SettingsResponse,
	scope api.PermissionScope,
	submitPatch func(api.UpdateSettingsRequest),
) uicomponents.SettingItem {
	effOn := resp.Effective.CLI.TipsEnabled()

	effCell, effTone := "○ off", uicomponents.ToneMuted
	preview := "effective: disabled"

	if effOn {
		effCell, effTone = "● on", uicomponents.ToneSuccess
		preview = "effective: enabled"
	}

	overCell := "default (on)"
	if scope != api.ScopeGlobal {
		overCell = "global-only (press s)"
	} else if resp.Global.CLI != nil && resp.Global.CLI.Tips != nil {
		overCell = fmt.Sprintf("%v", *resp.Global.CLI.Tips)
	}

	var lockedReason string
	if scope != api.ScopeGlobal {
		lockedReason = "global-only (press s to switch to Global)"
	}

	return uicomponents.SettingItem{
		ID:            "tips",
		Label:         "Interactive CLI tips",
		Description:   "Show workflow hints and idle /compact or /clear nudges above the composer.",
		Key:           "cli.tips",
		Effective:     effCell,
		EffectiveTone: effTone,
		Override:      overCell,
		Preview:       preview,
		LockedReason:  lockedReason,
		OnToggle: func() {
			next := !effOn
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Tips: api.PatchSet(next)},
			})
		},
		OnReset: func() {
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Tips: api.PatchReset[bool]()},
			})
		},
	}
}

func buildCopyOnSelectItem(
	resp api.SettingsResponse,
	scope api.PermissionScope,
	submitPatch func(api.UpdateSettingsRequest),
) uicomponents.SettingItem {
	effOn := resp.Effective.CLI.CopyOnSelectEnabled()

	effCell, effTone := "○ off", uicomponents.ToneMuted
	preview := "effective: disabled"

	if effOn {
		effCell, effTone = "● on", uicomponents.ToneSuccess
		preview = "effective: enabled"
	}

	overCell := "default (on)"
	if scope != api.ScopeGlobal {
		overCell = "global-only (press s)"
	} else if resp.Global.CLI != nil && resp.Global.CLI.CopyOnSelect != nil {
		overCell = fmt.Sprintf("%v", *resp.Global.CLI.CopyOnSelect)
	}

	var lockedReason string
	if scope != api.ScopeGlobal {
		lockedReason = "global-only (press s to switch to Global)"
	}

	return uicomponents.SettingItem{
		ID:            "copy_on_select",
		Label:         "Copy on select",
		Description:   "Automatically copy selected transcript text to the clipboard on drag release.",
		Key:           "cli.copy_on_select",
		Effective:     effCell,
		EffectiveTone: effTone,
		Override:      overCell,
		Preview:       preview,
		LockedReason:  lockedReason,
		OnToggle: func() {
			next := !effOn
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{CopyOnSelect: api.PatchSet(next)},
			})
		},
		OnReset: func() {
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{CopyOnSelect: api.PatchReset[bool]()},
			})
		},
	}
}

func buildIconsItem(
	resp api.SettingsResponse,
	scope api.PermissionScope,
	resolvedMode icon.Mode,
	submitPatch func(api.UpdateSettingsRequest),
) uicomponents.SettingItem {
	effMode := resp.Effective.CLI.IconsMode()

	effCell := effMode
	effTone := uicomponents.ToneSuccess

	if effMode == string(api.IconModeAuto) {
		effCell = fmt.Sprintf("auto (%s)", resolvedMode)
		effTone = uicomponents.ToneAccent
	}

	overCell := "default (auto)"
	if scope != api.ScopeGlobal {
		overCell = "global-only (press s)"
	} else if resp.Global.CLI != nil && resp.Global.CLI.Icons != nil {
		overCell = *resp.Global.CLI.Icons
	}

	var lockedReason string
	if scope != api.ScopeGlobal {
		lockedReason = "global-only (press s to switch to Global)"
	}

	return uicomponents.SettingItem{
		ID:            "icons",
		Label:         "Icons",
		Description:   "Terminal icon mode (auto-detect Nerd Font, nerd, unicode, or ascii).",
		Key:           "cli.icons",
		Effective:     effCell,
		EffectiveTone: effTone,
		Override:      overCell,
		Preview:       "effective: " + effCell,
		LockedReason:  lockedReason,
		OnToggle: func() {
			next := nextIconMode(effMode)
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Icons: api.PatchSet(next)},
			})
		},
		OnReset: func() {
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Icons: api.PatchReset[string]()},
			})
		},
	}
}

func nextIconMode(current string) string {
	order := []string{
		string(api.IconModeAuto),
		string(api.IconModeNerd),
		string(api.IconModeUnicode),
		string(api.IconModeASCII),
	}

	for i, mode := range order {
		if strings.EqualFold(strings.TrimSpace(current), mode) {
			return order[(i+1)%len(order)]
		}
	}

	return order[0]
}

func buildBellItem(
	resp api.SettingsResponse,
	scope api.PermissionScope,
	submitPatch func(api.UpdateSettingsRequest),
) uicomponents.SettingItem {
	effMode := resp.Effective.CLI.BellMode()
	effTone := bellTone(effMode)

	overCell := "default (unfocused)"
	if scope != api.ScopeGlobal {
		overCell = "global-only (press s)"
	} else if resp.Global.CLI != nil && resp.Global.CLI.Bell != nil {
		overCell = *resp.Global.CLI.Bell
	}

	var lockedReason string
	if scope != api.ScopeGlobal {
		lockedReason = "global-only (press s to switch to Global)"
	}

	return uicomponents.SettingItem{
		ID:            "bell",
		Label:         "Terminal bell",
		Description:   "Ring terminal bell on blocked, done, or error (unfocused, always, or off).",
		Key:           "cli.bell",
		Effective:     effMode,
		EffectiveTone: effTone,
		Override:      overCell,
		Preview:       "effective: " + effMode,
		LockedReason:  lockedReason,
		OnToggle: func() {
			next := nextBellMode(effMode)
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Bell: api.PatchSet(next)},
			})
		},
		OnReset: func() {
			submitPatch(api.UpdateSettingsRequest{
				Scope: api.ScopeGlobal,
				CLI:   &api.CLIPatch{Bell: api.PatchReset[string]()},
			})
		},
	}
}

func bellTone(mode string) uicomponents.Tone {
	if mode == string(api.BellModeOff) {
		return uicomponents.ToneMuted
	}

	return uicomponents.ToneSuccess
}

func nextBellMode(current string) string {
	order := []string{
		string(api.BellModeUnfocused),
		string(api.BellModeAlways),
		string(api.BellModeOff),
	}

	for i, mode := range order {
		if strings.EqualFold(strings.TrimSpace(current), mode) {
			return order[(i+1)%len(order)]
		}
	}

	return order[0]
}

func buildShellItem(
	doc api.Settings,
	resp api.SettingsResponse,
	ctx ScopedEditorContext,
	submitPatch func(api.UpdateSettingsRequest),
) uicomponents.SettingItem {
	effVal := effectiveShellValue(resp.Effective, resp.Defaults.ShellDefault)
	scopeVal := scopeShellValue(doc)

	effTone := uicomponents.ToneAccent
	if effVal != api.DefaultShell {
		effTone = uicomponents.ToneSuccess
	}

	overCell := "inherited"
	if scopeVal != nil && strings.TrimSpace(*scopeVal) != "" {
		overCell = strings.TrimSpace(*scopeVal)
	}

	initial := effVal
	if scopeVal != nil && strings.TrimSpace(*scopeVal) != "" {
		initial = strings.TrimSpace(*scopeVal)
	}

	return uicomponents.SettingItem{
		ID:            "shell",
		Label:         "Shell",
		Description:   "Shell executable used by the bash tool (auto, preset, or custom path).",
		Key:           "shell.program",
		Effective:     effVal,
		EffectiveTone: effTone,
		Override:      overCell,
		Preview:       "effective: " + effVal,
		CanEdit:       true,
		EditTitle:     fmt.Sprintf("Edit Shell (%s):", ctx.ScopeTitle),
		InitialValue:  initial,
		Placeholder:   cmp.Or(resp.Defaults.ShellDefault, api.DefaultShell),
		EditHelper:    "Enter auto, a preset (pwsh, powershell, git-bash), or an executable name/path.",
		Validate: func(val string) string {
			if _, err := shell.ValidatePreference(val); err != nil {
				return err.Error()
			}

			return ""
		},
		OnToggle: func() {
			next := nextShellPreset(initial, runtime.GOOS)
			submitPatch(api.UpdateSettingsRequest{
				Scope: ctx.Scope,
				Shell: &api.ShellPatch{Program: api.PatchSet(next)},
			})
		},
		OnEdit: func(val string) {
			norm, err := shell.ValidatePreference(val)
			if err != nil {
				return
			}

			submitPatch(api.UpdateSettingsRequest{
				Scope: ctx.Scope,
				Shell: &api.ShellPatch{Program: api.PatchSet(norm)},
			})
		},
		OnReset: func() {
			submitPatch(api.UpdateSettingsRequest{
				Scope: ctx.Scope,
				Shell: &api.ShellPatch{Program: api.PatchReset[string]()},
			})
		},
	}
}

func nextShellPreset(current, goos string) string {
	presets := []string{api.DefaultShell, "bash", "sh"}
	if goos == "windows" {
		presets = []string{api.DefaultShell, shell.PrefPwsh, shell.PrefPowerShell, shell.PrefGitBash}
	}

	for i, preset := range presets {
		if strings.EqualFold(strings.TrimSpace(current), preset) {
			return presets[(i+1)%len(presets)]
		}
	}

	return presets[0]
}

func scopeShellValue(doc api.Settings) *string {
	if doc.Shell == nil {
		return nil
	}

	return doc.Shell.Program
}

func effectiveShellValue(eff api.Settings, def string) string {
	if eff.Shell != nil && eff.Shell.Program != nil && strings.TrimSpace(*eff.Shell.Program) != "" {
		return strings.TrimSpace(*eff.Shell.Program)
	}

	return cmp.Or(strings.TrimSpace(def), api.DefaultShell)
}

func validateSingleLine(noun string) func(string) string {
	return func(val string) string {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return noun + " must not be empty"
		}

		if strings.ContainsAny(trimmed, "\n\r") {
			return noun + " must be a single line"
		}

		return ""
	}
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

func resolvedSettingsSections(resp api.SettingsResponse, resolvedMode icon.Mode) []uicomponents.KVSection {
	commitVal, commitTone := "disabled", uicomponents.ToneMuted
	if c := effectiveCommitValue(resp.Effective); c != "" {
		commitVal, commitTone = c, uicomponents.ToneSuccess
	}

	prVal, prTone := "disabled", uicomponents.ToneMuted
	if pr := effectivePRValue(resp.Effective); pr != "" {
		prVal, prTone = pr, uicomponents.ToneSuccess
	}

	tipsVal, tipsTone := "off", uicomponents.ToneMuted
	if resp.Effective.CLI.TipsEnabled() {
		tipsVal, tipsTone = "on", uicomponents.ToneSuccess
	}

	copyVal, copyTone := "off", uicomponents.ToneMuted
	if resp.Effective.CLI.CopyOnSelectEnabled() {
		copyVal, copyTone = "on", uicomponents.ToneSuccess
	}

	iconsMode := resp.Effective.CLI.IconsMode()
	iconsVal := iconsMode
	iconsTone := uicomponents.ToneSuccess

	if iconsMode == string(api.IconModeAuto) {
		iconsVal = fmt.Sprintf("auto (%s)", resolvedMode)
		iconsTone = uicomponents.ToneAccent
	}

	shellVal := effectiveShellValue(resp.Effective, resp.Defaults.ShellDefault)

	shellTone := uicomponents.ToneAccent
	if shellVal != api.DefaultShell {
		shellTone = uicomponents.ToneSuccess
	}

	var featureRows []uicomponents.SectionRow
	if len(resp.Defaults.PromptFeatures) == 0 {
		featureRows = []uicomponents.SectionRow{
			{Key: "Features:", Value: "none", Tone: uicomponents.ToneMuted},
		}
	} else {
		for _, feat := range resp.Defaults.PromptFeatures {
			val, tone := "off", uicomponents.ToneMuted
			if effectiveFeatureEnabled(resp.Effective, feat) {
				val, tone = "on", uicomponents.ToneSuccess
			}

			featureRows = append(featureRows, uicomponents.SectionRow{
				Key:   feat.Name + ":",
				Value: val,
				Tone:  tone,
			})
		}
	}

	effAppend := scopeAppendLines(resp.Effective)

	var appendRows []uicomponents.SectionRow
	if len(effAppend) == 0 {
		appendRows = []uicomponents.SectionRow{
			{Key: "Instructions:", Value: "none", Tone: uicomponents.ToneMuted},
		}
	} else {
		appendRows = append(appendRows, uicomponents.SectionRow{
			Key:   "Instructions:",
			Value: fmt.Sprintf("%d (global then project)", len(effAppend)),
			Tone:  uicomponents.ToneAccent,
		})

		for _, line := range effAppend {
			appendRows = append(appendRows, uicomponents.SectionRow{
				Text:   "- " + line,
				Tone:   uicomponents.ToneDefault,
				Indent: 2,
			})
		}
	}

	return []uicomponents.KVSection{
		{
			Title: "Attribution",
			Rows: []uicomponents.SectionRow{
				{Key: "Commit:", Value: commitVal, Tone: commitTone},
				{Key: "PR:", Value: prVal, Tone: prTone},
			},
		},
		{
			Title: "CLI",
			Rows: []uicomponents.SectionRow{
				{Key: "Interactive tips:", Value: tipsVal, Tone: tipsTone},
				{Key: "Copy on select:", Value: copyVal, Tone: copyTone},
				{Key: "Icons:", Value: iconsVal, Tone: iconsTone},
				{
					Key:   "Terminal bell:",
					Value: resp.Effective.CLI.BellMode(),
					Tone:  bellTone(resp.Effective.CLI.BellMode()),
				},
			},
		},
		{
			Title: "Shell",
			Rows: []uicomponents.SectionRow{
				{Key: "Shell:", Value: shellVal, Tone: shellTone},
			},
		},
		{
			Title: "Prompt features",
			Rows:  featureRows,
		},
		{
			Title: "Appended instructions",
			Rows:  appendRows,
		},
		{
			Title: "Files",
			Rows: []uicomponents.SectionRow{
				{Key: "Global:", Value: format.ShortenHomePath(resp.Paths.Global), Tone: uicomponents.ToneAccent},
				{Key: "Project:", Value: format.ShortenHomePath(resp.Paths.Project), Tone: uicomponents.ToneAccent},
			},
		},
	}
}
