package components

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func sampleSettingsResponse() api.SettingsResponse {
	commitGlobal := api.DefaultCommitAttribution
	prGlobal := api.DefaultPRAttribution
	commitProj := ""
	tipsGlobal := true
	iconsGlobal := api.DefaultIconsMode
	bellGlobal := api.DefaultBellMode
	shellGlobal := "pwsh"

	return api.SettingsResponse{
		Global: api.Settings{
			Attribution: &api.AttributionSettings{
				Commit: &commitGlobal,
				PR:     &prGlobal,
			},
			Prompts: &api.PromptSettings{
				Features: map[string]bool{"mermaid": false},
				Append:   []string{"Global instruction one."},
			},
			CLI:   &api.CLISettings{Tips: &tipsGlobal, Icons: &iconsGlobal, Bell: &bellGlobal},
			Shell: &api.ShellSettings{Program: &shellGlobal},
		},
		Project: api.Settings{
			Attribution: &api.AttributionSettings{
				Commit: &commitProj,
			},
			Prompts: &api.PromptSettings{
				Features: map[string]bool{"mermaid": true},
				Append:   []string{"Project instruction one."},
			},
		},
		Effective: api.Settings{
			Attribution: &api.AttributionSettings{
				Commit: &commitProj,
				PR:     &prGlobal,
			},
			Prompts: &api.PromptSettings{
				Features: map[string]bool{"mermaid": true, "math": true},
				Append:   []string{"Global instruction one.", "Project instruction one."},
			},
			CLI:   &api.CLISettings{Tips: &tipsGlobal, Icons: &iconsGlobal, Bell: &bellGlobal},
			Shell: &api.ShellSettings{Program: &shellGlobal},
		},
		Defaults: api.SettingsDefaults{
			CommitAttribution: api.DefaultCommitAttribution,
			PRAttribution:     api.DefaultPRAttribution,
			PromptFeatures: []api.PromptFeatureInfo{
				{
					Name:           "mermaid",
					DefaultEnabled: true,
					Description:    "Enable fenced Mermaid diagram guidance (flowcharts, sequence, ER diagrams).",
				},
				{
					Name:           "math",
					DefaultEnabled: true,
					Description:    "Enable LaTeX math formatting guidance ($...$ and $$...$$).",
				},
			},
			TipsDefault:  true,
			IconsDefault: api.DefaultIconsMode,
			BellDefault:  api.DefaultBellMode,
			ShellDefault: api.DefaultShell,
		},
		Paths: api.SettingsPaths{
			Global:  "~/.config/tasksmith/settings.json",
			Project: "~/.local/share/tasksmith/workspaces/abc/settings.json",
		},
	}
}

func renderSettingsEditor(t *testing.T, st *controller.Controller, props SettingsConfigEditorProps) *testutils.App {
	t.Helper()

	editor := kx.FC("SettingsEditorTestApp", func(_ kx.NoProps) kx.Node {
		return SettingsConfigEditor.Props(props)
	})

	app := testutils.StartApp(t, controller.Provider(st, editor()), 100, 30)
	t.Cleanup(app.Stop)
	app.AwaitFrame(testutils.DefaultWaitTimeout)

	return app
}

type settingsPatchRecorder struct {
	mu      sync.Mutex
	patches []api.UpdateSettingsRequest
	closes  int
}

func (r *settingsPatchRecorder) patch(req api.UpdateSettingsRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.patches = append(r.patches, req)
}

func (r *settingsPatchRecorder) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closes++
}

func (r *settingsPatchRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.patches)
}

func (r *settingsPatchRecorder) last() api.UpdateSettingsRequest {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.patches[len(r.patches)-1]
}

func (r *settingsPatchRecorder) closeCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.closes
}

func TestSettingsConfigEditorGeneralTabAndScopeSwitch(t *testing.T) {
	st := testStore(t)
	rec := &settingsPatchRecorder{}

	app := renderSettingsEditor(t, st, SettingsConfigEditorProps{
		Response: sampleSettingsResponse(),
		OnPatch:  rec.patch,
		OnClose:  rec.close,
	})
	out := app.Text()

	for _, want := range []string{
		"Settings",
		"[1 General]",
		"2 Prompts",
		"3 Instructions (1)",
		"4 Effective",
		"scope: [Project] · Global",
		"File: ~/.local/share/tasksmith/workspaces/abc/settings.json",
		"Commit attribution",
		"○ disabled",
		"PR attribution",
		"● default",
		"inherited",
		"Interactive CLI tips",
		"Icons",
		"auto (nerd)",
		"Terminal bell",
		"unfocused",
		"global-only",
		"Shell",
		"pwsh",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in General tab:\n%s", want, out)
		}
	}

	// Toggle Commit attribution in Project scope (currently disabled "" -> enables default).
	app.Press(key.Key{Code: 't', Text: "t"})
	app.WaitFor(func(_ string) bool { return rec.count() == 1 })

	p := rec.last()
	if p.Scope != api.ScopeProject ||
		p.Attribution == nil ||
		!p.Attribution.Commit.Set ||
		p.Attribution.Commit.Value == nil ||
		*p.Attribution.Commit.Value != api.DefaultCommitAttribution {
		t.Fatalf("unexpected commit toggle patch: %+v", p)
	}

	// Move down to Interactive CLI tips (row 2): locked on Project scope.
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })

	app.Press(key.Key{Code: 't', Text: "t"})
	app.AwaitFrame(testutils.DefaultWaitTimeout)

	if rec.count() != 1 {
		t.Fatalf("cli.tips must not mutate from Project scope, count=%d", rec.count())
	}

	// Switch to Global scope via 's', then toggle cli.tips off.
	app.Press(key.Key{Code: 's', Text: "s"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "scope: Project · [Global]") &&
			strings.Contains(txt, "File: ~/.config/tasksmith/settings.json")
	})

	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })
	app.Press(key.Key{Code: ' ', Text: " "})
	app.WaitFor(func(_ string) bool { return rec.count() == 2 })

	p = rec.last()
	if p.Scope != api.ScopeGlobal ||
		p.CLI == nil ||
		!p.CLI.Tips.Set ||
		p.CLI.Tips.Value == nil ||
		*p.CLI.Tips.Value {
		t.Fatalf("unexpected cli.tips toggle patch: %+v", p)
	}

	// Reset cli.tips with 'r'.
	app.Press(key.Key{Code: 'r', Text: "r"})
	app.WaitFor(func(_ string) bool { return rec.count() == 3 })

	p = rec.last()
	if p.Scope != api.ScopeGlobal || p.CLI == nil || !p.CLI.Tips.Set || p.CLI.Tips.Value != nil {
		t.Fatalf("unexpected cli.tips reset patch: %+v", p)
	}

	// Esc closes the editor.
	app.Press(key.Key{Code: key.KeyEscape})
	app.WaitFor(func(_ string) bool { return rec.closeCalls() == 1 })
}

func TestSettingsConfigEditorInlineAttributionEdit(t *testing.T) {
	st := testStore(t)
	rec := &settingsPatchRecorder{}

	app := renderSettingsEditor(t, st, SettingsConfigEditorProps{
		Response: sampleSettingsResponse(),
		OnPatch:  rec.patch,
	})

	// Open inline edit for Commit attribution (currently "" in Project scope).
	app.Press(key.Key{Code: 'e', Text: "e"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "Edit Commit attribution (Project):")
	})

	app.Type("Assisted-by: Agent")
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "Assisted-by: Agent") })

	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(txt string) bool {
		return rec.count() == 1 && !strings.Contains(txt, "Edit Commit attribution (Project):")
	})

	p := rec.last()
	if p.Attribution == nil ||
		!p.Attribution.Commit.Set ||
		p.Attribution.Commit.Value == nil ||
		*p.Attribution.Commit.Value != "Assisted-by: Agent" {
		t.Fatalf("unexpected inline edit patch: %+v", p)
	}

	// Open inline edit again and cancel with Esc — must not submit or close editor.
	app.Press(key.Key{Code: 'e', Text: "e"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "Edit Commit attribution (Project):")
	})

	app.Press(key.Key{Code: key.KeyEscape})
	app.WaitFor(func(txt string) bool {
		return !strings.Contains(txt, "Edit Commit attribution (Project):")
	})

	if rec.count() != 1 || rec.closeCalls() != 0 {
		t.Fatalf("unexpected count=%d closes=%d after inline cancel", rec.count(), rec.closeCalls())
	}
}

func TestSettingsConfigEditorPromptsAndInstructionsAndEffectiveTabs(t *testing.T) {
	st := testStore(t)
	rec := &settingsPatchRecorder{}

	app := renderSettingsEditor(t, st, SettingsConfigEditorProps{
		Response: sampleSettingsResponse(),
		OnPatch:  rec.patch,
	})

	// Tab 2: Prompts (dynamic features).
	app.Press(key.Key{Code: '2', Text: "2"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "[2 Prompts]") &&
			strings.Contains(txt, "mermaid") &&
			strings.Contains(txt, "math")
	})

	// Toggle mermaid off in Project scope.
	app.Press(key.Key{Code: ' ', Text: " "})
	app.WaitFor(func(_ string) bool { return rec.count() == 1 })

	p := rec.last()
	if p.Scope != api.ScopeProject ||
		p.Prompts == nil ||
		p.Prompts.Features["mermaid"] == nil ||
		*p.Prompts.Features["mermaid"] {
		t.Fatalf("unexpected prompt toggle patch: %+v", p)
	}

	// Reset mermaid override with 'r'.
	app.Press(key.Key{Code: 'r', Text: "r"})
	app.WaitFor(func(_ string) bool { return rec.count() == 2 })

	p = rec.last()
	if val, ok := p.Prompts.Features["mermaid"]; !ok || val != nil {
		t.Fatalf("expected nil feature value on reset, got %+v", p.Prompts.Features)
	}

	// Tab 3: Instructions.
	app.Press(key.Key{Code: '3', Text: "3"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "[3 Instructions (1)]") &&
			strings.Contains(txt, "Project instruction one.") &&
			strings.Contains(txt, "Inherited from Global (1)") &&
			strings.Contains(txt, "Global instruction one.")
	})

	// Try submitting empty instruction -> shows validation error.
	app.Press(key.Key{Code: 'a', Text: "a"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "Add instruction (Project):")
	})

	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "Instruction must not be empty")
	})

	app.Type("Second rule.")
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "Second rule.") })

	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(txt string) bool {
		return rec.count() == 3 && !strings.Contains(txt, "Add instruction (Project):")
	})

	p = rec.last()

	wantAppend := []string{"Project instruction one.", "Second rule."}
	if p.Prompts == nil || !p.Prompts.Append.Set || p.Prompts.Append.Value == nil ||
		!slices.Equal(*p.Prompts.Append.Value, wantAppend) {
		t.Fatalf("unexpected append add patch: %+v", p)
	}

	// Delete the highlighted instruction with 'd' (resets since only 1 in fixture).
	app.Press(key.Key{Code: 'd', Text: "d"})
	app.WaitFor(func(_ string) bool { return rec.count() == 4 })

	p = rec.last()
	if p.Prompts == nil || !p.Prompts.Append.Set || p.Prompts.Append.Value != nil {
		t.Fatalf("expected append reset when deleting last line, got %+v", p)
	}

	// Tab 4: Effective preview.
	app.Press(key.Key{Code: '4', Text: "4"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "[4 Effective]") &&
			strings.Contains(txt, "Icons:") &&
			strings.Contains(txt, "auto (nerd)") &&
			strings.Contains(txt, "Terminal bell:") &&
			strings.Contains(txt, "unfocused") &&
			strings.Contains(txt, "Shell:") &&
			strings.Contains(txt, "pwsh") &&
			strings.Contains(txt, "Prompt features") &&
			strings.Contains(txt, "Appended instructions") &&
			strings.Contains(txt, "Global instruction one.")
	})
}

func TestSettingsConfigEditorIconsCycleAndReset(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })
	icon.SetMode(icon.ModeUnicode)

	st := testStore(t)
	rec := &settingsPatchRecorder{}

	resp := sampleSettingsResponse()
	app := renderSettingsEditor(t, st, SettingsConfigEditorProps{
		Response: resp,
		OnPatch:  rec.patch,
	})

	// Project scope locks cli.icons as global-only and shows "auto (unicode)".
	out := app.Text()
	if !strings.Contains(out, "auto (unicode)") {
		t.Fatalf("expected auto (unicode) in General tab when resolved mode is unicode:\n%s", out)
	}

	app.Press(key.Key{Code: 's', Text: "s"})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "scope: Project · [Global]") })

	// Navigate to Icons row (index 4).
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.copy_on_select") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.icons") })

	// Cycling auto -> nerd -> unicode -> ascii -> auto.
	app.Press(key.Key{Code: ' ', Text: " "})
	app.WaitFor(func(_ string) bool { return rec.count() == 1 })

	p := rec.last()
	if p.Scope != api.ScopeGlobal ||
		p.CLI == nil ||
		!p.CLI.Icons.Set ||
		p.CLI.Icons.Value == nil ||
		*p.CLI.Icons.Value != string(api.IconModeNerd) {
		t.Fatalf("expected first icons cycle to nerd, got %+v", p)
	}

	if got := nextIconMode(string(api.IconModeNerd)); got != string(api.IconModeUnicode) {
		t.Fatalf("nextIconMode(nerd) = %q, want unicode", got)
	}

	if got := nextIconMode(string(api.IconModeUnicode)); got != string(api.IconModeASCII) {
		t.Fatalf("nextIconMode(unicode) = %q, want ascii", got)
	}

	if got := nextIconMode(string(api.IconModeASCII)); got != string(api.IconModeAuto) {
		t.Fatalf("nextIconMode(ascii) = %q, want auto", got)
	}

	// Reset cli.icons with 'r'.
	app.Press(key.Key{Code: 'r', Text: "r"})
	app.WaitFor(func(_ string) bool { return rec.count() == 2 })

	p = rec.last()
	if p.Scope != api.ScopeGlobal || p.CLI == nil || !p.CLI.Icons.Set || p.CLI.Icons.Value != nil {
		t.Fatalf("unexpected cli.icons reset patch: %+v", p)
	}
}

func TestSettingsConfigEditorBellCycleAndReset(t *testing.T) {
	st := testStore(t)
	rec := &settingsPatchRecorder{}

	app := renderSettingsEditor(t, st, SettingsConfigEditorProps{
		Response: sampleSettingsResponse(),
		OnPatch:  rec.patch,
	})

	// Switch to Global scope so cli.bell is editable.
	app.Press(key.Key{Code: 's', Text: "s"})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "scope: Project · [Global]") })

	// Navigate to Terminal bell row (index 5).
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.copy_on_select") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.icons") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.bell") })

	// Space cycles unfocused -> always.
	app.Press(key.Key{Code: ' ', Text: " "})
	app.WaitFor(func(_ string) bool { return rec.count() == 1 })

	p := rec.last()
	if p.Scope != api.ScopeGlobal ||
		p.CLI == nil ||
		!p.CLI.Bell.Set ||
		p.CLI.Bell.Value == nil ||
		*p.CLI.Bell.Value != string(api.BellModeAlways) {
		t.Fatalf("expected first bell cycle to always, got %+v", p)
	}

	// Reset cli.bell with 'r'.
	app.Press(key.Key{Code: 'r', Text: "r"})
	app.WaitFor(func(_ string) bool { return rec.count() == 2 })

	p = rec.last()
	if p.Scope != api.ScopeGlobal || p.CLI == nil || !p.CLI.Bell.Set || p.CLI.Bell.Value != nil {
		t.Fatalf("unexpected cli.bell reset patch: %+v", p)
	}
}

func TestSettingsConfigEditorShellCycleEditAndReset(t *testing.T) {
	st := testStore(t)
	rec := &settingsPatchRecorder{}

	resp := sampleSettingsResponse()
	auto := api.DefaultShell
	resp.Global.Shell = nil
	resp.Effective.Shell = &api.ShellSettings{Program: &auto}

	app := renderSettingsEditor(t, st, SettingsConfigEditorProps{
		Response: resp,
		OnPatch:  rec.patch,
	})

	// Navigate to Shell row (index 6).
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.copy_on_select") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.icons") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.bell") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: shell.program") })

	// Space cycles from "auto" to the first OS preset.
	app.Press(key.Key{Code: ' ', Text: " "})
	app.WaitFor(func(_ string) bool { return rec.count() == 1 })

	p := rec.last()
	if p.Scope != api.ScopeProject ||
		p.Shell == nil ||
		!p.Shell.Program.Set ||
		p.Shell.Program.Value == nil ||
		*p.Shell.Program.Value == "" {
		t.Fatalf("unexpected shell cycle patch: %+v", p)
	}

	// 'e' opens inline custom path edit.
	app.Press(key.Key{Code: 'e', Text: "e"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "Edit Shell (Project):")
	})

	// Clear existing "auto" text and enter custom path.
	for range len("auto") {
		app.Press(key.Key{Code: key.KeyBackspace})
	}

	app.Type("/opt/bin/zsh")
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "/opt/bin/zsh") })

	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(txt string) bool {
		return rec.count() == 2 && !strings.Contains(txt, "Edit Shell (Project):")
	})

	p = rec.last()
	if p.Scope != api.ScopeProject ||
		p.Shell == nil ||
		!p.Shell.Program.Set ||
		p.Shell.Program.Value == nil ||
		*p.Shell.Program.Value != "/opt/bin/zsh" {
		t.Fatalf("unexpected shell edit patch: %+v", p)
	}

	// 'r' resets shell override to inherit.
	app.Press(key.Key{Code: 'r', Text: "r"})
	app.WaitFor(func(_ string) bool { return rec.count() == 3 })

	p = rec.last()
	if p.Scope != api.ScopeProject || p.Shell == nil || !p.Shell.Program.Set || p.Shell.Program.Value != nil {
		t.Fatalf("unexpected shell reset patch: %+v", p)
	}
}

func TestSettingsConfigEditorNarrowRender(t *testing.T) {
	st := testStore(t)
	_ = theme.Get()

	out := testutils.Render(t, controller.Provider(st, SettingsConfigEditor.Props(SettingsConfigEditorProps{
		Response: sampleSettingsResponse(),
	})), 48, 20)

	if !strings.Contains(out, "Settings") || !strings.Contains(out, "Commit attribution") {
		t.Fatalf("narrow render missing expected labels:\n%s", out)
	}
}

func TestSettingsConfigEditorCopyOnSelectToggleAndReset(t *testing.T) {
	st := testStore(t)
	rec := &settingsPatchRecorder{}

	app := renderSettingsEditor(t, st, SettingsConfigEditorProps{
		Response: sampleSettingsResponse(),
		OnPatch:  rec.patch,
	})

	// Switch to Global scope so cli.copy_on_select is editable.
	app.Press(key.Key{Code: 's', Text: "s"})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "scope: Project · [Global]") })

	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.copy_on_select") })

	// Default is on; toggling sends false.
	app.Press(key.Key{Code: ' ', Text: " "})
	app.WaitFor(func(_ string) bool { return rec.count() == 1 })

	p := rec.last()
	if p.Scope != api.ScopeGlobal ||
		p.CLI == nil ||
		!p.CLI.CopyOnSelect.Set ||
		p.CLI.CopyOnSelect.Value == nil ||
		*p.CLI.CopyOnSelect.Value {
		t.Fatalf("expected copy_on_select toggle to false, got %+v", p)
	}

	// Reset cli.copy_on_select with 'r'.
	app.Press(key.Key{Code: 'r', Text: "r"})
	app.WaitFor(func(_ string) bool { return rec.count() == 2 })

	p = rec.last()
	if p.Scope != api.ScopeGlobal ||
		p.CLI == nil ||
		!p.CLI.CopyOnSelect.Set ||
		p.CLI.CopyOnSelect.Value != nil {
		t.Fatalf("unexpected cli.copy_on_select reset patch: %+v", p)
	}
}
