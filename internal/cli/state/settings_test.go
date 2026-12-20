package state_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
)

func TestCLISettingsTipsRoundTripPreservesAttribution(t *testing.T) {
	testutils.SetupXDG(t, "cli-settings-tips")

	app := state.NewApp()
	if !app.Get().TipsEnabled {
		t.Fatal("expected TipsEnabled default to be true")
	}

	if !state.LoadTipsEnabled() {
		t.Fatal("expected LoadTipsEnabled default to be true when settings.json is absent")
	}

	// Seed settings.json via daemon UpdateGlobalAttribution with angle brackets
	// and verify prompts survive CLI updates too.
	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	rawSeed, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read seeded settings.json: %v", err)
	}

	injected := strings.Replace(
		string(rawSeed),
		"\n}",
		",\n  \"prompts\": {\n    \"features\": {\n      \"mermaid\": false\n    }\n  }\n}",
		1,
	)
	if err := os.WriteFile(globalPath, []byte(injected), 0o600); err != nil {
		t.Fatalf("write seeded prompts: %v", err)
	}

	// Disable tips from CLI and verify attribution + unescaped angle brackets survive.
	if err := state.SaveTipsEnabled(app, false); err != nil {
		t.Fatalf("SaveTipsEnabled(false): %v", err)
	}

	if app.Get().TipsEnabled {
		t.Fatal("expected reactive AppState.TipsEnabled to become false")
	}

	if state.LoadTipsEnabled() {
		t.Fatal("expected LoadTipsEnabled() to return false after save")
	}

	globalPath, err = workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	info, err := os.Stat(globalPath)
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}

	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Errorf("settings.json mode = %o, want 0600", perm)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}

	content := string(raw)
	if !strings.Contains(content, api.DefaultCommitAttribution) || strings.Contains(content, `\u003c`) {
		t.Fatalf("expected unescaped attribution angle brackets after CLI write, got:\n%s", content)
	}

	wsSettings, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("workspace.LoadGlobalSettings: %v", err)
	}

	if wsSettings.Attribution == nil ||
		wsSettings.Attribution.Commit == nil ||
		*wsSettings.Attribution.Commit != api.DefaultCommitAttribution {
		t.Fatalf("expected attribution preserved, got %+v", wsSettings.Attribution)
	}

	if wsSettings.CLI == nil || wsSettings.CLI.TipsEnabled() {
		t.Fatalf("expected cli.tips=false in workspace settings, got %+v", wsSettings.CLI)
	}

	if wsSettings.Prompts == nil || wsSettings.Prompts.Features["mermaid"] {
		t.Fatalf("expected prompts.features.mermaid=false preserved after SaveTipsEnabled, got %+v", wsSettings.Prompts)
	}

	// Now update attribution from daemon side and verify cli.tips=false survives.
	if err := workspace.UpdateGlobalAttribution(api.DisabledAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution(disabled): %v", err)
	}

	if state.LoadTipsEnabled() {
		t.Fatal("expected cli.tips=false to survive daemon attribution update")
	}

	// LoadCLISettings populates a fresh AppStore from disk.
	fresh := state.NewApp()
	state.LoadCLISettings(fresh)

	if fresh.Get().TipsEnabled {
		t.Fatal("expected LoadCLISettings to load false from disk")
	}

	// Re-enabling tips preserves disabled attribution and updates store.
	if err := state.SaveTipsEnabled(fresh, true); err != nil {
		t.Fatalf("SaveTipsEnabled(true): %v", err)
	}

	if !fresh.Get().TipsEnabled || !state.LoadTipsEnabled() {
		t.Fatal("expected tips to be re-enabled")
	}

	wsSettings, err = workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("workspace.LoadGlobalSettings after re-enable: %v", err)
	}

	if wsSettings.Attribution == nil || wsSettings.Attribution.Commit == nil || *wsSettings.Attribution.Commit != "" {
		t.Fatalf("expected disabled attribution preserved after re-enabling tips, got %+v", wsSettings.Attribution)
	}
}

func TestCLISettingsIconsApplyAndFallbackFlag(t *testing.T) {
	testutils.SetupXDG(t, "cli-settings-icons")
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	if got := state.LoadIconsMode(); got != api.DefaultIconsMode {
		t.Fatalf("LoadIconsMode() when absent = %q, want %q", got, api.DefaultIconsMode)
	}

	// 1. Auto mode with SSH fallback sets UsingIconFallback=true and ModeUnicode.
	t.Setenv("SSH_CONNECTION", "10.0.0.1 22 10.0.0.2 22")
	t.Setenv("TERM_PROGRAM", "ghostty")

	app := state.NewApp()
	state.LoadCLISettings(app)

	st := app.Get()
	if st.IconMode != string(icon.ModeAuto) ||
		st.ResolvedIconMode != string(icon.ModeUnicode) ||
		!st.UsingIconFallback {
		t.Fatalf("expected auto+SSH fallback state, got %+v", st)
	}

	if icon.ResolvedMode() != icon.ModeUnicode {
		t.Fatalf("icon.ResolvedMode() = %q, want %q", icon.ResolvedMode(), icon.ModeUnicode)
	}

	// 2. Explicit "unicode" sets ModeUnicode with UsingIconFallback=false.
	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte(`{"cli":{"icons":"unicode"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := state.LoadIconsMode(); got != string(icon.ModeUnicode) {
		t.Fatalf("LoadIconsMode() = %q, want unicode", got)
	}

	state.LoadCLISettings(app)

	st = app.Get()
	if st.IconMode != string(icon.ModeUnicode) ||
		st.ResolvedIconMode != string(icon.ModeUnicode) ||
		st.UsingIconFallback {
		t.Fatalf("expected explicit unicode with UsingIconFallback=false, got %+v", st)
	}

	// 3. Explicit "ascii" sets ModeASCII with UsingIconFallback=false.
	state.ApplyIconMode(app, string(icon.ModeASCII))

	st = app.Get()
	if st.IconMode != string(icon.ModeASCII) ||
		st.ResolvedIconMode != string(icon.ModeASCII) ||
		st.UsingIconFallback ||
		icon.ResolvedMode() != icon.ModeASCII {
		t.Fatalf("expected ascii state without fallback flag, got %+v (resolved=%q)", st, icon.ResolvedMode())
	}

	// 4. Auto mode under Ghostty (non-SSH) detects Nerd Font with UsingIconFallback=false.
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TERM_PROGRAM", "ghostty")

	state.ApplyIconMode(app, string(icon.ModeAuto))

	st = app.Get()
	if st.IconMode != string(icon.ModeAuto) ||
		st.ResolvedIconMode != string(icon.ModeNerd) ||
		st.UsingIconFallback ||
		icon.ResolvedMode() != icon.ModeNerd {
		t.Fatalf("expected auto+ghostty nerd without fallback flag, got %+v", st)
	}
}

func TestCLISettingsBellLoadAndDefault(t *testing.T) {
	testutils.SetupXDG(t, "cli-settings-bell")

	if got := state.LoadBellMode(); got != api.DefaultBellMode {
		t.Fatalf("LoadBellMode() when absent = %q, want %q", got, api.DefaultBellMode)
	}

	app := state.NewApp()
	state.LoadCLISettings(app)

	if got := app.Get().SelectBellMode(); got != api.DefaultBellMode {
		t.Fatalf("SelectBellMode() default = %q, want %q", got, api.DefaultBellMode)
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte(`{"cli":{"bell":"always"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := state.LoadBellMode(); got != string(api.BellModeAlways) {
		t.Fatalf("LoadBellMode() = %q, want always", got)
	}

	state.LoadCLISettings(app)

	if got := app.Get().SelectBellMode(); got != string(api.BellModeAlways) {
		t.Fatalf("SelectBellMode() after load = %q, want always", got)
	}
}
