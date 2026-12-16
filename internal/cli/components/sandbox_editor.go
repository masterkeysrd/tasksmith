package components

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const policyLabelCol = 22

// SandboxConfigEditorStyles holds themed styles for [SandboxConfigEditor].
type SandboxConfigEditorStyles struct {
	AlertBox style.Style
	Muted    style.Style
	Warn     style.Style
	Wrap     style.Style
}

// NewSandboxConfigEditorStyles constructs [SandboxConfigEditorStyles] from the active theme scheme.
func NewSandboxConfigEditorStyles(s *theme.Scheme) SandboxConfigEditorStyles {
	c := styles.NewCommon(s)

	return SandboxConfigEditorStyles{
		AlertBox: c.Column.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)).
			MarginTop(1).
			MarginBottom(1),
		Muted: c.Muted.WhiteSpace(style.WhiteSpacePre),
		Warn:  c.Warning.Bold(true).WhiteSpace(style.WhiteSpacePre),
		Wrap:  c.Muted.OverflowWrap(style.OverflowWrapAnywhere),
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
	scopeSettings := func(scope api.PermissionScope) api.SandboxSettings {
		if scope == api.ScopeGlobal {
			return props.Response.Global
		}

		return props.Response.Project
	}

	makePage := func(ctx ScopedEditorContext) sandboxPageData {
		return sandboxPageData{
			SandboxConfigEditorProps: props,
			Ctx:                      ctx,
			Settings:                 scopeSettings(ctx.Scope),
		}
	}

	return ScopedEditorShell.Props(ScopedEditorShellProps{
		Title:        "Sandbox",
		Saving:       props.Saving,
		ErrorMessage: props.ErrorMessage,
		OnClearError: props.OnClearError,
		OnClose:      props.OnClose,
		Tabs: []ScopedTab{
			{
				Label:   "Policy",
				Content: func(ctx ScopedEditorContext) kx.Node { return SandboxPolicyPage.Props(makePage(ctx)) },
			},
			{
				LabelFunc: func(ctx ScopedEditorContext) string {
					return fmt.Sprintf("Exclusions (%d)", len(scopeSettings(ctx.Scope).ExcludedCommands))
				},
				Content: func(ctx ScopedEditorContext) kx.Node { return SandboxExcludedPage.Props(makePage(ctx)) },
			},
			{
				Label:     "Effective",
				HideScope: true,
				Content: func(ctx ScopedEditorContext) kx.Node {
					return uicomponents.SectionedKV.Props(uicomponents.SectionedKVProps{
						Sections:      resolvedSandboxSections(props.Response),
						MinLabelWidth: policyLabelCol,
						Width:         ctx.Width,
					})
				},
			},
		},
	})
})

type sandboxPageData struct {
	SandboxConfigEditorProps
	Ctx      ScopedEditorContext
	Settings api.SandboxSettings
}

// SandboxPolicyPage renders host status metadata and the interactive policy table.
var SandboxPolicyPage = kx.FC("SandboxPolicyPage", func(p sandboxPageData) kx.Node {
	sheet := styles.Use(NewSandboxConfigEditorStyles)
	warnIcon := icon.UseGlyph(icon.WarningGlyph)
	activeLocked := p.LockedKnobs[p.Ctx.Scope]
	rows := sandboxPolicyRows()
	items := make([]uicomponents.SettingItem, len(rows))

	for i, r := range rows {
		items[i] = buildSandboxPolicyItem(r, p, activeLocked)
	}

	return kx.Fragment(
		sandboxStatusBanner(sheet, warnIcon, p.SessionMode, p.Response.Availability, p.Response.Restricted),
		term.Box.Style(
			style.S().MarginTop(1),
			uicomponents.SettingList.Props(uicomponents.SettingListProps{
				HeaderLabel:     "Setting",
				HeaderEffective: "Effective",
				HeaderOverride:  p.Ctx.ScopeTitle + " override",
				Items:           items,
				Width:           p.Ctx.Width,
				LabelWidth:      policyLabelCol,
				ResetHint:       "x",
				OnSwitchScope:   p.Ctx.SwitchScope,
				OnClearError:    p.OnClearError,
			}),
		),
	)
})

// SandboxExcludedPage renders the scoped excludedCommands editor.
var SandboxExcludedPage = kx.FC("SandboxExcludedPage", func(p sandboxPageData) kx.Node {
	sheet := styles.Use(NewSandboxConfigEditorStyles)
	excluded := p.Settings.ExcludedCommands
	inherited := p.Response.Global.ExcludedCommands
	allowUnsandboxed := knobValue(p.Response.Effective, KnobAllowUnsandboxed)
	effExclusionsOff := allowUnsandboxed != nil && !*allowUnsandboxed

	var shownInherited []string
	if p.Ctx.Scope == api.ScopeProject && len(inherited) > 0 {
		shownInherited = inherited
	}

	return kx.Fragment(
		kx.If(effExclusionsOff, func() kx.Node {
			return term.Box(
				term.BoxProps{},
				term.Span.Style(
					sheet.Warn,
					icon.Warning(),
					kx.Text(` Inactive: "Allow unsandboxed" is off, so excluded commands still run sandboxed.`),
				),
			)
		}),
		uicomponents.EditableList.Props(uicomponents.EditableListProps{
			Header:          fmt.Sprintf("Excluded commands — %s (%d)", p.Ctx.ScopeTitle, len(excluded)),
			Items:           excluded,
			EmptyText:       `No excluded commands. Press a to add one (e.g. "git commit *").`,
			InheritedHeader: fmt.Sprintf("Inherited from Global (%d) — press s to edit Global", len(inherited)),
			Inherited:       shownInherited,
			Width:           p.Ctx.Width,
			AddLabel:        fmt.Sprintf("Add excluded command pattern (%s):", p.Ctx.ScopeTitle),
			EditLabel:       fmt.Sprintf("Edit excluded command pattern (%s):", p.Ctx.ScopeTitle),
			Helper:          "Examples: git commit *, docker build *, make release",
			DeleteHint:      "d",
			Validate: func(val string) string {
				if errMsg := validateSingleLine("Pattern")(val); errMsg != "" {
					return errMsg
				}

				if slices.Contains(excluded, strings.TrimSpace(val)) {
					return "That pattern is already excluded"
				}

				return ""
			},
			ValidateEdit: func(idx int, val string) string {
				if errMsg := validateSingleLine("Pattern")(val); errMsg != "" {
					return errMsg
				}

				trimmed := strings.TrimSpace(val)
				if trimmed != excluded[idx] && slices.Contains(excluded, trimmed) {
					return "Another exclusion already uses that pattern"
				}

				return ""
			},
			OnAdd: func(val string) {
				if p.OnAddExcluded != nil {
					p.OnAddExcluded(p.Ctx.Scope, strings.TrimSpace(val))
				}
			},
			OnEdit: func(idx int, val string) {
				trimmed := strings.TrimSpace(val)
				if trimmed != excluded[idx] && p.OnEditExcluded != nil {
					p.OnEditExcluded(p.Ctx.Scope, excluded[idx], trimmed)
				}
			},
			OnDelete: func(idx int) {
				if p.OnRemoveExcluded != nil {
					p.OnRemoveExcluded(p.Ctx.Scope, excluded[idx])
				}
			},
			OnSwitchScope: p.Ctx.SwitchScope,
			OnClearError:  p.OnClearError,
		}),
	)
})

func sandboxStatusBanner(
	sheet SandboxConfigEditorStyles,
	warnIcon string,
	sessionMode api.SandboxMode,
	avail api.SandboxAvailability,
	restricted bool,
) kx.Node {
	session := "none"
	if sessionMode != "" {
		session = fmt.Sprintf("%s sandbox (mode edits apply to new sessions)", sessionMode)
	}

	backend := uicomponents.KVItem{
		Label: "Host backend",
		Value: warnIcon + " unavailable — sessions run with local isolation",
		Tone:  uicomponents.ToneWarning,
	}
	if avail.Available {
		backend.Value = "✔ " + avail.Backend + " available"
		backend.Tone = uicomponents.ToneSuccess
	} else if avail.Backend != "" {
		backend.Value = warnIcon + " " + avail.Backend + " unavailable"
	}

	trust := uicomponents.KVItem{
		Label: "Workspace trust",
		Value: "✔ trusted",
		Tone:  uicomponents.ToneSuccess,
	}
	if restricted {
		trust.Value = warnIcon + " untrusted (unsandboxed execution disabled)"
		trust.Tone = uicomponents.ToneWarning
	}

	return kx.Fragment(
		uicomponents.KVList.Props(uicomponents.KVListProps{
			MinLabelWidth: 17,
			Items:         []uicomponents.KVItem{{Label: "Active session", Value: session}, backend},
		}),
		kx.If(!avail.Available && (avail.Error != "" || avail.Remediation != ""), func() kx.Node {
			return term.Box.Style(
				sheet.AlertBox,
				uicomponents.Alert.Props(
					uicomponents.AlertProps{
						Tone: uicomponents.ToneWarning,
					},
					kx.If(avail.Error != "", func() kx.Node {
						return term.Box(term.BoxProps{}, term.Span.Style(sheet.Muted, kx.Text("error: "+avail.Error)))
					}),
					kx.If(avail.Remediation != "", func() kx.Node {
						return term.Box(
							term.BoxProps{},
							term.Span.Style(sheet.Wrap, kx.Text("Fix: "+avail.Remediation)),
						)
					}),
				),
			)
		}),
		uicomponents.KVList.Props(uicomponents.KVListProps{
			MinLabelWidth: 17,
			Items:         []uicomponents.KVItem{trust},
		}),
	)
}

func buildSandboxPolicyItem(
	r sandboxPolicyRow,
	p sandboxPageData,
	activeLocked map[SandboxPolicyKnob]string,
) uicomponents.SettingItem {
	var effectiveCell, overrideCell string
	effTone := uicomponents.ToneMuted

	if r.knob == "" {
		effMode := cmp.Or(p.Response.Effective.Mode, api.SandboxLocal)
		effectiveCell = "● " + string(effMode)

		effTone = uicomponents.ToneWarning
		if effMode == api.SandboxNative {
			effTone = uicomponents.ToneSuccess
		}
	} else {
		eff := knobValue(p.Response.Effective, r.knob)
		effectiveCell = "○ off"

		if eff != nil && *eff {
			effectiveCell = "● on"
			effTone = uicomponents.ToneSuccess
		}
	}

	var lockedReason string

	if reason, locked := activeLocked[r.knob]; locked {
		overrideCell = "locked (" + reason + ")"
		lockedReason = "locked: edit that scope (s) or its pinning setting to change this"
	} else if r.knob == "" {
		if p.Settings.Mode != "" {
			overrideCell = string(p.Settings.Mode)
		} else {
			overrideCell = "inherited"
		}
	} else if val := knobValue(p.Settings, r.knob); val != nil {
		overrideCell = fmt.Sprintf("%v", *val)
	} else {
		overrideCell = "inherited"
	}

	update := func(reset bool) {
		if r.knob == "" {
			if p.OnSetMode != nil {
				var mode api.SandboxMode
				if !reset {
					mode = nextSandboxMode(p.Settings.Mode, p.Response.Effective.Mode)
				}

				p.OnSetMode(p.Ctx.Scope, mode)
			}

			return
		}

		if activeLocked[r.knob] != "" || p.OnToggleKnob == nil {
			return
		}

		var value *bool

		if !reset {
			base := cmp.Or(knobValue(p.Settings, r.knob), knobValue(p.Response.Effective, r.knob))
			if base == nil {
				return
			}

			next := !*base
			value = &next
		}

		p.OnToggleKnob(p.Ctx.Scope, r.knob, value)
	}

	return uicomponents.SettingItem{
		ID:            r.key,
		Label:         r.label,
		Description:   r.desc,
		Key:           r.key,
		Effective:     effectiveCell,
		EffectiveTone: effTone,
		Override:      overrideCell,
		LockedReason:  lockedReason,
		OnToggle:      func() { update(false) },
		OnReset:       func() { update(true) },
	}
}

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

type sandboxPolicyRow struct {
	knob  SandboxPolicyKnob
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

func nextSandboxMode(current, effective api.SandboxMode) api.SandboxMode {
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

func boolOnOffTone(v *bool, onTone uicomponents.Tone) (string, uicomponents.Tone) {
	if v != nil && *v {
		return "on", onTone
	}

	return "off", uicomponents.ToneMuted
}

func resolvedSandboxSections(resp api.SandboxResponse) []uicomponents.KVSection {
	eff := resp.Effective

	mode := cmp.Or(eff.Mode, api.SandboxLocal)
	modeTone := uicomponents.ToneSuccess

	if mode != api.SandboxNative {
		modeTone = uicomponents.ToneWarning
	}

	failVal, failTone := boolOnOffTone(eff.FailIfUnavailable, uicomponents.ToneSuccess)
	unsandboxedVal, unsandboxedTone := boolOnOffTone(eff.AllowUnsandboxed, uicomponents.ToneWarning)
	autoBashVal, autoBashTone := boolOnOffTone(eff.AutoAllowBash, uicomponents.ToneSuccess)

	netMode := cmp.Or(eff.Network.Mode, api.SandboxNetworkOpen)
	netTone := uicomponents.ToneWarning

	switch netMode {
	case api.SandboxNetworkDisabled:
		netTone = uicomponents.ToneSuccess
	case api.SandboxNetworkAllowlist:
		netTone = uicomponents.ToneAccent
	}

	postureRows := []uicomponents.SectionRow{
		{Key: "Mode:", Value: string(mode), Tone: modeTone},
		{Key: "Fail if unavailable:", Value: failVal, Tone: failTone},
		{Key: "Allow unsandboxed:", Value: unsandboxedVal, Tone: unsandboxedTone},
		{Key: "Auto-allow bash:", Value: autoBashVal, Tone: autoBashTone},
		{Key: "Network:", Value: string(netMode), Tone: netTone},
	}

	for _, d := range eff.Network.AllowedDomains {
		postureRows = append(postureRows, uicomponents.SectionRow{
			Indent: 2,
			Spans: []uicomponents.SectionSpan{
				{Text: "allow ", Tone: uicomponents.ToneSuccess},
				{Text: d, Tone: uicomponents.ToneDefault},
			},
		})
	}

	for _, d := range eff.Network.DeniedDomains {
		postureRows = append(postureRows, uicomponents.SectionRow{
			Indent: 2,
			Spans: []uicomponents.SectionSpan{
				{Text: "deny ", Tone: uicomponents.ToneError},
				{Text: d, Tone: uicomponents.ToneDefault},
			},
		})
	}

	if len(eff.ExcludedCommands) == 0 {
		postureRows = append(postureRows, uicomponents.SectionRow{
			Key:   "Excluded commands:",
			Value: "none",
			Tone:  uicomponents.ToneMuted,
		})
	} else {
		postureRows = append(postureRows, uicomponents.SectionRow{
			Key:        "Excluded commands:",
			Value:      fmt.Sprintf("%d", len(eff.ExcludedCommands)),
			Tone:       uicomponents.ToneWarning,
			Suffix:     " (union of scopes)",
			SuffixTone: uicomponents.ToneMuted,
		})

		for _, pattern := range eff.ExcludedCommands {
			postureRows = append(postureRows, uicomponents.SectionRow{
				Text:   pattern,
				Tone:   uicomponents.ToneWarning,
				Indent: 2,
			})
		}
	}

	fsRows := []uicomponents.SectionRow{
		{
			Key:   "Working directory:",
			Value: format.ShortenHomePath(resp.ResolvedPaths.WorkDir),
			Tone:  uicomponents.ToneAccent,
		},
	}

	pathSections := []struct {
		title string
		paths []string
		tone  uicomponents.Tone
	}{
		{title: "Allow write", paths: resp.ResolvedPaths.AllowWrite, tone: uicomponents.ToneSuccess},
		{title: "Deny write", paths: resp.ResolvedPaths.DenyWrite, tone: uicomponents.ToneError},
		{title: "Deny read", paths: resp.ResolvedPaths.DenyRead, tone: uicomponents.ToneError},
		{title: "Allow read", paths: resp.ResolvedPaths.AllowRead, tone: uicomponents.ToneSuccess},
	}

	for _, sec := range pathSections {
		if len(sec.paths) == 0 {
			fsRows = append(fsRows, uicomponents.SectionRow{
				Key:   sec.title + ":",
				Value: "none",
				Tone:  uicomponents.ToneMuted,
			})

			continue
		}

		fsRows = append(fsRows, uicomponents.SectionRow{
			Key:   sec.title + ":",
			Value: fmt.Sprintf("%d", len(sec.paths)),
			Tone:  sec.tone,
		})

		for _, path := range sec.paths {
			fsRows = append(fsRows, uicomponents.SectionRow{
				Text:   format.ShortenHomePath(path),
				Tone:   sec.tone,
				Indent: 2,
			})
		}
	}

	return []uicomponents.KVSection{
		{Title: "Posture", Rows: postureRows},
		{Title: "Filesystem", Rows: fsRows},
	}
}
